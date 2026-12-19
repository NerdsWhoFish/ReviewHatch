package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/brand"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	urfavecli "github.com/urfave/cli/v3"
	"go.opentelemetry.io/otel/propagation"
)

func reviewerCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "reviewer", Usage: "Submit an assigned reviewer verdict", ArgsUsage: "ASSIGNMENT_ID",
		Flags: []urfavecli.Flag{
			&urfavecli.BoolFlag{Name: "approve", Usage: "Approve the reviewed revision"},
			&urfavecli.BoolFlag{Name: "deny", Usage: "Request changes to the reviewed revision"},
			&urfavecli.StringFlag{Name: "reason", Usage: "Reviewer feedback, required with --deny"},
		},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if cmd.Args().Len() != 1 || !validReviewerID(cmd.Args().First()) {
				return errors.New("provide one reviewer assignment ID")
			}
			if cmd.Bool("approve") == cmd.Bool("deny") {
				return errors.New("choose exactly one of --approve and --deny")
			}
			decision := "approve"
			reason := strings.TrimSpace(cmd.String("reason"))
			if cmd.Bool("deny") {
				decision = "deny"
				if reason == "" {
					return errors.New("--deny requires a non-empty --reason")
				}
			}
			cfg, err := cli.LoadConfig(cmd)
			if err != nil {
				return err
			}
			verdict := review.ReviewerVerdictInput{AssignmentID: cmd.Args().First(), Decision: decision, Reason: reason}
			token, _ := brand.LookupEnv("REVIEWER_TOKEN")
			if err := submitReviewerVerdict(ctx, cfg.Agent.Socket, token, verdict); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.Root().Writer, "Reviewer verdict recorded.")
			return err
		},
	}
}

func validReviewerID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_'
	}) == -1
}

func submitReviewerVerdict(ctx context.Context, socket, token string, verdict review.ReviewerVerdictInput) error {
	if len(token) < 32 || len(token) > 128 {
		return errors.New("a reviewer assignment credential is required")
	}
	switch verdict.Decision {
	case "approve":
		verdict.Decision = review.Approved
	case "deny":
		verdict.Decision = review.Denied
	default:
		return errors.New("invalid reviewer verdict")
	}
	client := newAgentClient(socket, token)
	body, err := json.Marshal(verdict)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, agentCallTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://reviewhatch/reviewer/v1/verdict", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(request.Header))
	response, err := client.http.Do(request)
	if err != nil {
		return errors.New("could not contact the reviewer verdict interface")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return client.withDetails().statusError(response)
	}
	return nil
}
