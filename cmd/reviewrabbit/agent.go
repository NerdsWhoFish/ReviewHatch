package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/brand"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	urfavecli "github.com/urfave/cli/v3"
)

const (
	maxAgentJSON = 24 << 20

	// Bounds non-held calls so a hung broker cannot stall the agent.
	agentCallTimeout = 4 * time.Second
	maxRetryPause    = 4 * time.Second
)

// Hooks wait out a broker restart instead of failing the turn.
var agentRetryWindow = 30 * time.Second

type agentClient struct {
	http    *http.Client
	token   string
	timeout time.Duration
	details bool
}

type agentStatus int

func (code agentStatus) Error() string {
	return fmt.Sprintf("agent interface returned HTTP %d", code)
}

type agentStatusDetail struct {
	status agentStatus
	code   string
	text   string
}

func (e agentStatusDetail) Error() string { return e.status.Error() + ": " + e.text }
func (e agentStatusDetail) Unwrap() error { return e.status }

// The broker stayed unreachable or restarting for the whole retry window.
type agentUnavailable struct{ last error }

func (e agentUnavailable) Error() string { return "agent interface unavailable: " + e.last.Error() }
func (e agentUnavailable) Unwrap() error { return e.last }

func newAgentClient(path, token string) agentClient {
	dialer := &net.Dialer{Timeout: time.Second}
	return agentClient{token: token, timeout: agentCallTimeout, http: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", path)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (client agentClient) send(ctx context.Context, path string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(agentRetryWindow)
	backoff := 250 * time.Millisecond
	for {
		requested, err := client.attempt(ctx, path, body, output)
		if err == nil || !retryableAgentError(err) {
			return err
		}
		pause := max(backoff, requested)
		if time.Now().Add(pause).After(deadline) {
			return agentUnavailable{err}
		}
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return agentUnavailable{err}
		}
		backoff = min(2*backoff, maxRetryPause)
	}
}

func (client agentClient) attempt(ctx context.Context, path string, body []byte, output any) (time.Duration, error) {
	if client.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, client.timeout)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://reviewhatch/agent/v1/"+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+client.token)
	result, err := client.http.Do(request)
	if err != nil {
		return 0, fmt.Errorf("connect to the local agent interface: %w", err)
	}
	defer func() { _ = result.Body.Close() }()
	if result.StatusCode != http.StatusOK {
		return retryAfter(result.Header.Get("Retry-After")), client.statusError(result)
	}
	if output == nil {
		return 0, nil
	}
	return 0, json.NewDecoder(io.LimitReader(result.Body, maxAgentJSON)).Decode(output)
}

func (client agentClient) statusError(result *http.Response) error {
	status := agentStatus(result.StatusCode)
	if !client.details {
		return status
	}
	var detail struct {
		Error string
		Code  string
	}
	decoder := json.NewDecoder(io.LimitReader(result.Body, 2048))
	if decoder.Decode(&detail) == nil && detail.Error != "" && strings.IndexFunc(detail.Error, unicode.IsControl) < 0 {
		return agentStatusDetail{status: status, code: detail.Code, text: detail.Error}
	}
	return status
}

// Retry only when the broker cannot have acted on the request or said it is
// starting or stopping. Brokers before 503 support answer 500 during a restart.
func retryableAgentError(err error) bool {
	if errors.Is(err, agentStatus(http.StatusServiceUnavailable)) || errors.Is(err, agentStatus(http.StatusInternalServerError)) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}

func retryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds <= 0 {
		return 0
	}
	return min(time.Duration(seconds)*time.Second, maxRetryPause)
}

func agentCommands() *urfavecli.Command {
	return &urfavecli.Command{Name: "agent", Usage: "Connect an agent session to ReviewRabbit", Commands: []*urfavecli.Command{
		{
			Name: "hook", Usage: "Handle a native codex or claude event from standard input", ArgsUsage: "HOST",
			Flags: []urfavecli.Flag{
				&urfavecli.BoolFlag{Name: "rewake", Usage: "Wait for feedback from an asyncRewake Claude hook"},
			},
			Action: func(ctx context.Context, cmd *urfavecli.Command) error {
				if cmd.Args().Len() != 1 {
					return errors.New("agent hook requires codex or claude")
				}
				input, err := agenthook.Decode(agenthook.Host(cmd.Args().First()), cmd.Root().Reader)
				if err != nil {
					return urfavecli.Exit(err, 2)
				}
				cfg, err := cli.LoadConfig(cmd)
				if err != nil {
					return urfavecli.Exit(err, 2)
				}
				if cmd.Bool("rewake") {
					return waitClaudeFeedback(ctx, cfg, input, cmd.Root().Writer)
				}
				return runHook(ctx, cfg, input, cmd.Root().Writer, cmd.Root().ErrWriter)
			},
		},
		agentRequest("register", "Register a session from JSON", "sessions", false),
		agentNameCommand(),
		agentDescribeCommand(),
		agentModeCommand(),
		agentNoteCommand(),
		agentReviewChangeCommand(),
		agentChangeStatusCommand(),
		agentRequest("submit", "Submit an edit, Markdown, or GitHub pull request from JSON", "reviews", false),
		agentRequest("applied", "Report whether a released edit was applied", "reviews/%s/applied", true),
		agentRequest("annotate", "Attach agent annotations to a review revision", "reviews/%s/annotations", true),
		agentRequest("claim", "Claim queued feedback for this session", "feedback/claim", false),
		agentRequest("ack", "Acknowledge a claimed feedback delivery", "feedback/%s/ack", true),
	}}
}

func agentIdentityFlags() []urfavecli.Flag {
	return []urfavecli.Flag{
		&urfavecli.StringFlag{Name: "host", Usage: "Use the credential for this installed native integration"},
		&urfavecli.StringFlag{Name: "session", Usage: "Native session ID"},
	}
}

func agentNameCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "name", Usage: "Set or clear this session's Inbox name", ArgsUsage: "[NAME]",
		Flags: append(agentIdentityFlags(), &urfavecli.BoolFlag{Name: "clear", Usage: "Restore the native title or default name"}),
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			update := review.SessionNameUpdate{Clear: cmd.Bool("clear")}
			switch {
			case update.Clear && cmd.Args().Len() == 0:
			case !update.Clear && cmd.Args().Len() == 1:
				name, err := review.NormalizeSessionName(cmd.Args().First())
				if err != nil {
					return errors.New("session name must be single-line text up to 160 bytes")
				}
				update.Name = &name
			default:
				return errors.New("provide a session name or --clear")
			}
			var result review.Session
			if err := sendSessionUpdate(ctx, cmd, "session/name", update, &result); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.Root().Writer, result.Name)
			return err
		},
	}
}

func agentDescribeCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "describe", Usage: "Set or clear this session's current work description", ArgsUsage: "[DESCRIPTION]",
		Flags: append(agentIdentityFlags(), &urfavecli.BoolFlag{Name: "clear", Usage: "Remove the current work description"}),
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			update := review.SessionDescriptionUpdate{Clear: cmd.Bool("clear")}
			switch {
			case update.Clear && cmd.Args().Len() == 0:
			case !update.Clear && cmd.Args().Len() == 1:
				description, err := review.NormalizeSessionDescription(cmd.Args().First())
				if err != nil {
					return fmt.Errorf("session description must be single-line text up to %d bytes", review.MaxSessionDescriptionBytes)
				}
				update.Description = &description
			default:
				return errors.New("provide a session description or --clear")
			}
			var result review.Session
			if err := sendSessionUpdate(ctx, cmd, "session/description", update, &result); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.Root().Writer, result.Description)
			return err
		},
	}
}

func sendSessionUpdate(ctx context.Context, cmd *urfavecli.Command, path string, update, result any) error {
	cfg, err := cli.LoadConfig(cmd)
	if err != nil {
		return err
	}
	token, err := requestToken(ctx, cfg, cmd)
	if err != nil {
		return err
	}
	return newAgentClient(cfg.Agent.Socket, token).send(ctx, path, update, result)
}

func agentModeCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "mode", Usage: "Set human review mode for this session", ArgsUsage: "blocking|non-blocking",
		Flags: agentIdentityFlags(),
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			mode := cmd.Args().First()
			if cmd.Args().Len() != 1 || (mode != review.Blocking && mode != review.NonBlocking) {
				return errors.New("agent mode requires blocking or non-blocking")
			}
			cfg, err := cli.LoadConfig(cmd)
			if err != nil {
				return err
			}
			token, err := requestToken(ctx, cfg, cmd)
			if err != nil {
				return err
			}
			update := review.SessionModeUpdate{Mode: mode}
			var result review.SessionModeUpdate
			if err := newAgentClient(cfg.Agent.Socket, token).send(ctx, "session/mode", update, &result); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, result.Mode)
			return err
		},
	}
}

// held lets a request wait for a human decision without a client deadline.
func (client agentClient) held() agentClient {
	client.timeout = 0
	return client
}

// withDetails surfaces the broker's error text to a person running the CLI.
func (client agentClient) withDetails() agentClient {
	client.details = true
	return client
}

func agentRequest(name, usage, path string, hasID bool) *urfavecli.Command {
	return &urfavecli.Command{
		Name: name, Usage: usage,
		Flags: agentIdentityFlags(),
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			route, err := requestPath(cmd, path, hasID)
			if err != nil {
				return err
			}
			cfg, err := cli.LoadConfig(cmd)
			if err != nil {
				return err
			}
			token, err := requestToken(ctx, cfg, cmd)
			if err != nil {
				return err
			}
			body, err := io.ReadAll(io.LimitReader(cmd.Root().Reader, maxAgentJSON+1))
			if err != nil || len(body) > maxAgentJSON || !json.Valid(body) {
				return errors.New("expected bounded JSON on standard input")
			}
			client := newAgentClient(cfg.Agent.Socket, token)
			if route == "reviews" {
				client = client.held()
				var proposal struct{ Kind string }
				if json.Unmarshal(body, &proposal) == nil && proposal.Kind == "github-pr" {
					client = client.withDetails()
				}
			}
			var result json.RawMessage
			if err := client.send(ctx, route, json.RawMessage(body), &result); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, string(result))
			return err
		},
	}
}

func requestPath(cmd *urfavecli.Command, path string, hasID bool) (string, error) {
	if !hasID && cmd.Args().Len() == 0 {
		return path, nil
	}
	id := cmd.Args().First()
	if hasID && cmd.Args().Len() == 1 && validRecordID(id) {
		return fmt.Sprintf(path, id), nil
	}
	return "", errors.New("invalid request arguments")
}

func validRecordID(id string) bool {
	return len(id) > 0 && len(id) <= 64 && strings.IndexFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	}) == -1
}

func requestToken(ctx context.Context, cfg config.Config, cmd *urfavecli.Command) (string, error) {
	host, session := agenthook.Host(cmd.String("host")), cmd.String("session")
	if host == "" && session == "" {
		if token, _ := brand.LookupEnv("AGENT_TOKEN"); len(token) >= 32 && len(token) <= 128 {
			return token, nil
		}
		host, session = agenthook.Codex, os.Getenv("CODEX_THREAD_ID")
	}
	if (host != agenthook.Codex && host != agenthook.Claude) || session == "" {
		return "", errors.New("provide REVIEWRABBIT_AGENT_TOKEN or a valid native host and session")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := trustedWorkingRoot(cfg, cwd)
	if err != nil {
		return "", err
	}
	event := agenthook.Event{Host: host, SessionID: session}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		return "", err
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	return token, registerHook(ctx, client, event, root)
}
