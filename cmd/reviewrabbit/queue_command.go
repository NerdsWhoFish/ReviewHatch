package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	urfavecli "github.com/urfave/cli/v3"
)

func queueCommand() *urfavecli.Command {
	return &urfavecli.Command{Name: "queue", Usage: "Batch proposed native edits for one review", Commands: []*urfavecli.Command{
		queueAction("hold", "Open a queue for proposed native edits"),
		queueAction("resume", "Check, review, and apply the queued batch"),
		queueAction("status", "Show the current edit queue"),
		queueAction("cancel", "Discard the current edit queue"),
	}}
}

func queueAction(action, usage string) *urfavecli.Command {
	return &urfavecli.Command{
		Name: action, Usage: usage, Flags: agentIdentityFlags(),
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if cmd.Args().Len() != 0 {
				return fmt.Errorf("queue %s does not accept positional arguments", action)
			}
			cfg, err := cli.LoadConfig(cmd)
			if err != nil {
				return err
			}
			token, err := requestToken(ctx, cfg, cmd)
			if err != nil {
				return err
			}
			client := newAgentClient(cfg.Agent.Socket, token).withDetails()
			output := cmd.Root().Writer
			if action == "resume" {
				return resumeEditQueue(ctx, client, output)
			}
			var queue review.EditQueue
			if err := client.send(ctx, "queue/"+action, struct{}{}, &queue); err != nil {
				return editQueueError(err)
			}
			switch action {
			case "hold":
				_, err = fmt.Fprintf(output, "Queue %s is open. Native edits will be held off disk until reviewrabbit queue resume succeeds.\n", queue.ID)
			case "cancel":
				_, err = fmt.Fprintf(output, "Cancelled queue %s and discarded its %d queued edit calls.\n", queue.ID, queue.Edits)
			default:
				_, err = fmt.Fprintf(output, "Queue %s is %s with %d edit calls across %d files. Expires at %s.\n",
					queue.ID, queue.Status, queue.Edits, queue.Files, queue.ExpiresAt.Local().Format(time.RFC3339))
			}
			if err == nil && action == "status" {
				for _, path := range queue.Paths {
					if _, err := fmt.Fprintln(output, "  "+path); err != nil {
						return err
					}
				}
			}
			return err
		},
	}
}

func editQueueError(err error) error {
	if errors.Is(err, agentStatus(http.StatusNotFound)) {
		return errors.New("no edit queue is open for this session")
	}
	return err
}

func resumeEditQueue(ctx context.Context, client agentClient, output io.Writer) error {
	var verdict review.Verdict
	if err := client.held().send(ctx, "queue/resume", struct{}{}, &verdict); err != nil {
		return editQueueError(err)
	}
	if !validRecordID(verdict.ID) {
		return errors.New("queue resume returned an invalid review ID")
	}
	var outcome error
	if verdict.Reason != "" {
		if _, err := fmt.Fprintln(output, verdict.Reason); err != nil {
			return err
		}
	}
	if verdict.Status != review.Applied {
		outcome = fmt.Errorf("queued batch %s ended with status %s", verdict.ID, verdict.Status)
	} else if _, err := fmt.Fprintf(output, "Applied the queued batch in review %s.\n", verdict.ID); err != nil {
		return err
	}
	if verdict.FeedbackID == "" {
		return outcome
	}
	response := hookResponse{client: client}
	if err := response.claim(ctx, verdict.FeedbackID); err != nil {
		return errors.Join(outcome, err)
	}
	if response.Feedback != "" {
		if _, err := fmt.Fprintln(output, response.Feedback); err != nil {
			return errors.Join(outcome, err)
		}
	}
	for _, id := range response.claims {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err := client.send(ackCtx, "feedback/"+id+"/ack", map[string]string{"state": "delivered"}, nil)
		cancel()
		outcome = errors.Join(outcome, err)
	}
	return outcome
}
