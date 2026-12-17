package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/prompts"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
	urfavecli "github.com/urfave/cli/v3"
)

func runHook(ctx context.Context, cfg config.Config, event agenthook.Event, output, diagnostics io.Writer) error {
	response, err := handleHook(ctx, cfg, event)
	if err != nil {
		message := "ReviewHatch could not complete a native hook. Check host configuration and service logs."
		if failure, ok := errors.AsType[hookFailure](err); ok {
			message = string(failure)
		}
		_, _ = fmt.Fprintln(diagnostics, message)
		if event.Name == agenthook.PreToolUse && event.IsEdit() {
			response.Deny = true
			response.Feedback, err = (prompts.Library{Dir: cfg.PromptsDir}).Render(prompts.OperationalMessage,
				prompts.Variables{Message: message})
			if err != nil {
				response.Feedback = message
			}
		}
		if event.Name == agenthook.Stop && event.TurnLint {
			response.ContinueTurn = true
			response.Feedback = message
		}
	}
	if err := agenthook.Respond(output, event, response.Response); err != nil {
		return err
	}
	for _, id := range response.claims {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err := response.client.send(ackCtx, "feedback/"+id+"/ack", map[string]string{"state": "delivered"}, nil)
		cancel()
		if err != nil {
			_, _ = fmt.Fprintln(diagnostics, "ReviewHatch feedback acknowledgement could not be recorded.")
		}
	}
	return nil
}

type hookResponse struct {
	agenthook.Response
	client agentClient
	claims []string
}

// Both the host and the agent can see these diagnostics.
type hookFailure string

func (e hookFailure) Error() string { return string(e) }

func brokerFailure(stage string, err error) hookFailure {
	prefix := "ReviewHatch " + stage + " failed. "
	if _, ok := errors.AsType[agentUnavailable](err); ok {
		return hookFailure(prefix + "ReviewHatch is restarting or unreachable. Retry the tool call in a few seconds. " +
			"If this continues, check that the Inbox is running and the agent socket matches the hook configuration.")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return hookFailure(prefix + "The hook ended before the broker replied. Check the Inbox for a pending review.")
	}
	if status, ok := errors.AsType[agentStatus](err); ok {
		return hookFailure(prefix + fmt.Sprintf("The broker returned HTTP %d. Check the service logs.", status))
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return hookFailure(prefix + "Check that the Inbox is running and the agent socket matches the hook configuration.")
	}
	return hookFailure(prefix + "Check the broker response and service logs.")
}

func handleHook(ctx context.Context, cfg config.Config, event agenthook.Event) (hookResponse, error) {
	if event.IsClaudeQuestion() {
		return relayClaudeQuestion(ctx, cfg, event), nil
	}
	checkTurn := event.ChecksTurnLint()
	if event.Name == agenthook.PostToolBatch && !checkTurn {
		return hookResponse{}, nil
	}
	if event.Name != agenthook.SessionEnd && !event.IsEdit() && !event.CanDeliver() && !checkTurn {
		return hookResponse{}, nil
	}
	root, err := trustedWorkingRoot(cfg, event.CWD)
	if err != nil {
		if checkTurn && event.Name == agenthook.Stop {
			return hookResponse{}, hookFailure("ReviewHatch could not finish turn lint from this directory. Return to a trusted workspace and retry.")
		}
		if !event.IsEdit() {
			return hookResponse{}, nil
		}
		return hookResponse{}, hookFailure("ReviewHatch could not authorize the working directory. Check the trusted project configuration.")
	}
	var prepared []agenthook.File
	var scope string
	if event.Name == agenthook.PreToolUse && event.IsEdit() {
		prepared, scope, err = previewEdit(cfg, event, root)
		if err != nil || len(prepared) == 0 {
			return hookResponse{}, err
		}
	}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		return hookResponse{}, hookFailure("ReviewHatch could not obtain the native session credential. Check the session identity and private integration data directory.")
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	response := hookResponse{client: client}
	if err := registerHook(ctx, client, event, root); err != nil {
		return response, brokerFailure("session registration", err)
	}
	if checkTurn {
		err := response.checkTurnLint(ctx, event.Name == agenthook.Stop)
		if err != nil || response.Feedback != "" || event.Name == agenthook.PostToolBatch {
			return response, err
		}
	}
	if event.Name == agenthook.SessionStart && event.Source != "compact" {
		if err := client.send(ctx, "session/start", struct{}{}, nil); err != nil && !errors.Is(err, agentStatus(http.StatusNotFound)) {
			return response, brokerFailure("session start", err)
		}
	}
	if event.Name == agenthook.SessionEnd {
		if err := client.send(ctx, "session/end", struct{}{}, nil); err != nil {
			return response, brokerFailure("session close", err)
		}
		return response, nil
	}
	if event.IsNativeQuestion() {
		observe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		call := review.NativeQuestionCall{TurnID: event.TurnID, ToolUseID: event.ToolUseID, Async: event.ToolName == "request_user_input_async"}
		_ = client.send(observe, "questions", call, nil)
		return response, nil
	}
	if event.IsNativeTaskUpdate() {
		publishCodexTasks(ctx, client, event)
		return response, nil
	}
	if event.IsEdit() {
		if event.EditKey() == "" {
			return response, hookFailure("ReviewHatch could not identify the edit. The native hook requires a session ID and tool invocation ID.")
		}
		switch event.Name {
		case agenthook.PreToolUse:
			return prepareEdit(ctx, cfg, event, root, response, prepared, scope)
		case agenthook.PostToolUse, agenthook.PostToolUseFailure:
			if err := finishEdit(ctx, cfg, event, root, response.client); err != nil {
				return response, err
			}
		}
	}
	if event.CanDeliver() {
		err := response.claim(ctx, "")
		return response, err
	}
	return response, nil
}

func previewEdit(cfg config.Config, event agenthook.Event, root string) ([]agenthook.File, string, error) {
	prepared, scope, err := prepareHookFiles(cfg, event, root)
	if err != nil {
		if reason, ok := agenthook.PreviewFailureReason(err); ok {
			return nil, "", hookFailure("ReviewHatch could not preview the edit because " + reason + ".")
		}
		if errors.Is(err, review.ErrForbidden) {
			return nil, "", hookFailure("ReviewHatch could not authorize an edit target. Check the project scope and path restrictions.")
		}
		return nil, "", hookFailure("ReviewHatch could not prepare the edit preview. Check the edit and its target files.")
	}
	return prepared, scope, nil
}

func prepareEdit(ctx context.Context, cfg config.Config, event agenthook.Event, root string, response hookResponse, prepared []agenthook.File, scope string) (hookResponse, error) {
	payload := sha256.Sum256(event.ToolInput)
	edit := review.Proposal{RequestID: event.EditKey(), Kind: "edit", Title: editTitle(prepared), PayloadDigest: hex.EncodeToString(payload[:]), Scope: scope, ReserveFeedback: true,
		DeferLint: event.TurnLint,
		NoteKey:   event.PatchNoteKey(scope, prepared),
		Subagent:  subagentLabel(ctx, cfg.Agent.CodexSocket, root, event),
		Files:     make([]review.File, 0, len(prepared))}
	for _, file := range prepared {
		edit.Files = append(edit.Files, review.File(file))
	}
	var verdict review.Verdict
	err := response.client.held().send(ctx, "reviews", edit, &verdict)
	if err != nil {
		return response, brokerFailure("review submission", err)
	}
	if verdict.Released {
		response, err := rememberRelease(ctx, cfg, event, response, verdict, edit)
		if err != nil {
			return response, hookFailure("ReviewHatch could not record the release receipt. Check permissions and free space in the private integration data directory.")
		}
		return response, nil
	}
	response.Deny = true
	if verdict.FeedbackID != "" {
		err := response.claim(ctx, verdict.FeedbackID)
		if err != nil {
			// The stored feedback stays pending when its template cannot render.
			return response, nil
		}
	}
	return response, nil
}

type releaseReceipt struct {
	Verdict review.Verdict    `json:"verdict"`
	Targets map[string]string `json:"targets"`
	Scope   string            `json:"scope,omitempty"`
	Input   string            `json:"input,omitempty"`
}

func rememberRelease(ctx context.Context, cfg config.Config, event agenthook.Event, response hookResponse, verdict review.Verdict, edit review.Proposal) (hookResponse, error) {
	targets := make(map[string]string, len(edit.Files))
	for _, file := range edit.Files {
		targets[file.Path] = ""
		if file.After != nil {
			sum := sha256.Sum256([]byte(*file.After))
			targets[file.Path] = hex.EncodeToString(sum[:])
		}
	}
	encoded, err := json.Marshal(releaseReceipt{Verdict: verdict, Targets: targets, Scope: edit.Scope, Input: event.InputDigest()})
	if err != nil {
		return response, err
	}
	dir := filepath.Join(cfg.DataDir, "released")
	if err := writePrivateOnce(dir, event.EditKey(), encoded); err != nil {
		_ = reportApplication(ctx, response.client, verdict, false)
		return response, err
	}
	return response, nil
}

func editTitle(files []agenthook.File) string {
	if len(files) == 1 {
		name := []rune(filepath.Base(files[0].Path))
		return "Edit " + string(name[:min(55, len(name))])
	}
	return fmt.Sprintf("Edit %d files", len(files))
}

func finishEdit(ctx context.Context, cfg config.Config, event agenthook.Event, root string, client agentClient) error {
	path := filepath.Join(cfg.DataDir, "released", event.EditKey())
	data, err := readPrivate(path, 2<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var receipt releaseReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return err
	}
	report := applicationReport{Revision: receipt.Verdict.Revision}
	if targetRoot, err := reviewScopeRoot(root, receipt.Scope); err == nil {
		report.Files = releaseMatches(targetRoot, receipt.Targets)
	}
	report.Applied = event.Name == agenthook.PostToolUse && len(report.Files) == len(receipt.Targets) && len(report.Files) != 0
	for _, file := range report.Files {
		report.Applied = report.Applied && file.Applied
	}
	// A concurrent hook's updatedInput can change the write after review.
	report.InputChanged = receipt.Input != "" && event.InputDigest() != receipt.Input
	if err := reportFileApplication(ctx, client, receipt.Verdict, report); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type appliedFile struct {
	Path    string `json:"path"`
	Applied bool   `json:"applied"`
}

type applicationReport struct {
	Revision     string        `json:"revision"`
	Applied      bool          `json:"applied"`
	Files        []appliedFile `json:"files,omitempty"`
	InputChanged bool          `json:"inputChanged,omitempty"`
}

func releaseMatches(directory string, targets map[string]string) []appliedFile {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	files := make([]appliedFile, 0, len(targets))
	for path, expected := range targets {
		files = append(files, appliedFile{Path: path, Applied: matchesTarget(root, path, expected)})
	}
	return files
}

// reportFileApplication falls back to the original body for a broker that
// rejects the per-file fields as unknown.
func reportFileApplication(ctx context.Context, client agentClient, verdict review.Verdict, report applicationReport) error {
	if !validRecordID(verdict.ID) {
		return errors.New("invalid released review ID")
	}
	err := client.send(ctx, "reviews/"+verdict.ID+"/applied", report, nil)
	if errors.Is(err, agentStatus(http.StatusBadRequest)) && (len(report.Files) != 0 || report.InputChanged) {
		return reportApplication(ctx, client, verdict, report.Applied)
	}
	return err
}

func matchesTarget(root *os.Root, path, expected string) bool {
	info, err := root.Lstat(path)
	if expected == "" {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return false
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return false
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, (8<<20)+1))
	return err == nil && n <= 8<<20 && hex.EncodeToString(hash.Sum(nil)) == expected
}

func reportApplication(ctx context.Context, client agentClient, verdict review.Verdict, applied bool) error {
	if !validRecordID(verdict.ID) {
		return errors.New("invalid released review ID")
	}
	return client.send(ctx, "reviews/"+verdict.ID+"/applied", struct {
		Revision string `json:"revision"`
		Applied  bool   `json:"applied"`
	}{verdict.Revision, applied}, nil)
}

func (response *hookResponse) claim(ctx context.Context, id string) error {
	var feedback review.Feedback
	err := response.client.send(ctx, "feedback/claim", map[string]string{"id": id}, &feedback)
	if errors.Is(err, agentStatus(http.StatusNotFound)) || errors.Is(err, agentStatus(http.StatusConflict)) {
		return nil
	}
	if err != nil {
		return err
	}
	if !validRecordID(feedback.ID) {
		return errors.New("invalid feedback delivery ID")
	}
	response.Feedback = feedback.Text
	response.claims = append(response.claims, feedback.ID)
	return nil
}

func registerHook(ctx context.Context, client agentClient, event agenthook.Event, root string) error {
	kind := string(event.Host)
	capabilities := []string{"edit", "annotations", "active_feedback"}
	if event.Host == agenthook.Codex {
		capabilities = append(capabilities, "wake")
	} else {
		capabilities = append(capabilities, "async_rewake")
	}
	id := []rune(event.SessionID)
	name := kind + " " + string(id[max(0, len(id)-8):])
	return client.send(ctx, "sessions", review.Registration{Agent: kind, Name: name,
		Root: root, NativeID: event.SessionID, Capabilities: capabilities, NativeTitle: claudeTitle(event)}, nil)
}

func claudeTitle(event agenthook.Event) *string {
	if event.Host != agenthook.Claude || (event.Name != agenthook.SessionStart && event.Name != agenthook.UserPromptSubmit) {
		return nil
	}
	var title *string
	if json.Unmarshal(event.SessionTitle, &title) != nil || title == nil {
		return nil
	}
	if *title == "" {
		return title
	}
	name, err := review.NormalizeSessionName(*title)
	if err != nil {
		return nil
	}
	return &name
}

func waitClaudeFeedback(ctx context.Context, cfg config.Config, event agenthook.Event, output io.Writer) error {
	if event.Host != agenthook.Claude || (event.Name != agenthook.SessionStart && event.Name != agenthook.Stop) {
		return errors.New("rewake requires a Claude SessionStart or Stop hook")
	}
	root, err := trustedWorkingRoot(cfg, event.CWD)
	if err != nil {
		return nil
	}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(token))
	lock, err := os.OpenFile(filepath.Join(cfg.DataDir, "rewake-"+hex.EncodeToString(digest[:])), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	} else if err != nil {
		return err
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	if err := registerHook(ctx, client, event, root); err != nil {
		return err
	}
	pause := rewakeMinPause
	for ctx.Err() == nil {
		started := time.Now()
		poll, cancel := context.WithTimeout(ctx, rewakePollSeconds*time.Second+agentCallTimeout)
		var feedback review.Feedback
		err := client.held().send(poll, "feedback/claim", map[string]int{"waitSeconds": rewakePollSeconds}, &feedback)
		cancel()
		if err == nil {
			return emitRewake(ctx, client, output, feedback)
		}
		// Only a poll the broker actually held open proves the loop is not spinning.
		if errors.Is(err, agentStatus(http.StatusNotFound)) && time.Since(started) >= rewakeMinPoll {
			pause = rewakeMinPause
			continue
		}
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
		pause = min(2*pause, rewakeMaxPause)
	}
	return nil
}

const (
	rewakePollSeconds = 25
	rewakeMinPoll     = 5 * time.Second
	rewakeMinPause    = time.Second
	rewakeMaxPause    = time.Minute
)

func emitRewake(ctx context.Context, client agentClient, output io.Writer, feedback review.Feedback) error {
	if !validRecordID(feedback.ID) {
		return errors.New("invalid feedback delivery ID")
	}
	if _, err := fmt.Fprintln(output, feedback.Text); err != nil {
		return err
	}
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = client.send(ackCtx, "feedback/"+feedback.ID+"/ack", map[string]string{"state": "delivered"}, nil)
	return urfavecli.Exit("", 2)
}

func trustedWorkingRoot(cfg config.Config, cwd string) (string, error) {
	return cfg.WorkingRoot(cwd)
}

func sessionToken(cfg config.Config, event agenthook.Event, root string) (string, error) {
	if len(event.SessionID) > 180 || strings.ContainsAny(event.SessionID, "\x00\r\n") {
		return "", errors.New("invalid native session ID")
	}
	path := filepath.Join(cfg.DataDir, "native-key")
	key, err := readPrivate(path, 32)
	if errors.Is(err, os.ErrNotExist) {
		generated := make([]byte, 32)
		rand.Read(generated)
		if err := writePrivateOnce(cfg.DataDir, "native-key", generated); err != nil {
			return "", err
		}
		key, err = readPrivate(path, 32)
	}
	if err != nil || len(key) != 32 {
		return "", errors.New("could not read the private native integration key")
	}
	return signSessionToken(key, event, root), nil
}

func signSessionToken(key []byte, event agenthook.Event, root string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, string(event.Host)+"\x00"+root+"\x00"+event.SessionID)
	return hex.EncodeToString(mac.Sum(nil))
}

func writePrivateOnce(directory, name string, data []byte) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("integration data directory must be private")
	}
	file, err := os.CreateTemp(directory, ".new-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(data)
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Link(file.Name(), filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func readPrivate(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, errors.New("invalid private integration file")
	}
	return os.ReadFile(path)
}
