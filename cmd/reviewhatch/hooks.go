package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/prompts"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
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
