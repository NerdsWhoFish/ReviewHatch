package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type questionRPCMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func watchCodexQuestion(ctx context.Context, cfg config.Config, session review.Session,
	call review.NativeQuestionCall, publish review.PublishQuestion) (review.QuestionResolution, error) {
	if !authenticatedCodexHook(cfg, session) {
		return review.QuestionResolution{}, review.ErrForbidden
	}
	if call.Async {
		return watchCodexAsyncQuestion(ctx, cfg.Agent.CodexSocket, session, call, publish)
	}
	return watchCodexSyncQuestion(ctx, cfg.Agent.CodexSocket, session, call, publish)
}

func watchCodexSyncQuestion(ctx context.Context, socket string, session review.Session,
	call review.NativeQuestionCall, publish review.PublishQuestion) (review.QuestionResolution, error) {
	attach, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client, err := connectCodex(attach, socket)
	if err != nil {
		return review.QuestionResolution{}, err
	}
	defer func() { _ = client.conn.CloseNow() }()
	thread, err := client.readThread(session)
	if err != nil || thread.Status.Type != "active" {
		return review.QuestionResolution{}, err
	}
	var question *nativeCodexQuestion
	err = client.resume(session.NativeID, func(message questionRPCMessage) {
		if found, ok := matchNativeCodexQuestion(message, session.NativeID, call); ok && question == nil {
			question = &found
		}
	})
	if err != nil {
		return review.QuestionResolution{}, err
	}
	if question == nil {
		// Unreplayed and completed means it was answered before we attached.
		completed, err := completedCodexItems(client, session.NativeID, call)
		if err != nil || len(completed) != 0 {
			return review.QuestionResolution{}, err
		}
		found, err := readNativeCodexQuestion(attach, client.conn, session.NativeID, call)
		if err != nil {
			return review.QuestionResolution{}, err
		}
		question = &found
	}
	if len(question.prompts) == 0 {
		return review.QuestionResolution{}, nil
	}
	answers := publish(question.prompts)
	if answers == nil {
		return review.QuestionResolution{}, nil
	}
	return relayCodexQuestion(ctx, client.conn, session.NativeID, call.TurnID, question.id, answers)
}

func authenticatedCodexHook(cfg config.Config, session review.Session) bool {
	return session.Agent == string(agenthook.Codex) && authenticatedNativeHook(cfg, session)
}

func authenticatedNativeHook(cfg config.Config, session review.Session) bool {
	host := agenthook.Host(session.Agent)
	if host != agenthook.Codex && host != agenthook.Claude {
		return false
	}
	root, err := cfg.AuthorizedRoot(session.Root)
	if err != nil || root != session.Root {
		return false
	}
	key, err := readPrivate(filepath.Join(cfg.DataDir, "native-key"), 32)
	if err != nil || len(key) != 32 {
		return false
	}
	event := agenthook.Event{Host: host, SessionID: session.NativeID}
	token := signSessionToken(key, event, root)
	digest := sha256.Sum256([]byte(token))
	return hmac.Equal([]byte(session.Credential), []byte(hex.EncodeToString(digest[:])))
}

// A nil prompts list means the question is secret and stays in Codex.
type nativeCodexQuestion struct {
	id      json.RawMessage
	prompts []review.QuestionPrompt
}

func matchNativeCodexQuestion(message questionRPCMessage, thread string, call review.NativeQuestionCall) (nativeCodexQuestion, bool) {
	if message.Method != "item/tool/requestUserInput" {
		return nativeCodexQuestion{}, false
	}
	var input struct {
		ThreadID  string `json:"threadId"`
		TurnID    string `json:"turnId"`
		ItemID    string `json:"itemId"`
		Questions []struct {
			review.QuestionPrompt
			IsSecret bool `json:"isSecret"`
		} `json:"questions"`
	}
	if json.Unmarshal(message.Params, &input) != nil || input.ThreadID != thread ||
		input.TurnID != call.TurnID || input.ItemID != call.ToolUseID ||
		len(message.ID) == 0 || bytes.Equal(message.ID, []byte("null")) {
		return nativeCodexQuestion{}, false
	}
	prompts := make([]review.QuestionPrompt, 0, len(input.Questions))
	for _, question := range input.Questions {
		if question.IsSecret {
			return nativeCodexQuestion{id: message.ID}, true
		}
		prompts = append(prompts, question.QuestionPrompt)
	}
	return nativeCodexQuestion{id: message.ID, prompts: prompts}, true
}

func readNativeCodexQuestion(ctx context.Context, conn *websocket.Conn, thread string,
	call review.NativeQuestionCall) (nativeCodexQuestion, error) {
	for {
		var message questionRPCMessage
		if err := wsjson.Read(ctx, conn, &message); err != nil {
			return nativeCodexQuestion{}, err
		}
		if question, ok := matchNativeCodexQuestion(message, thread, call); ok {
			return question, nil
		}
	}
}

type codexQuestionResolution struct {
	resolved bool
	err      error
}

func relayCodexQuestion(ctx context.Context, conn *websocket.Conn, thread, turn string,
	id json.RawMessage, answers <-chan map[string]string) (review.QuestionResolution, error) {
	done := make(chan codexQuestionResolution, 1)
	go func() {
		resolved, err := waitCodexQuestionResolution(ctx, conn, thread, turn, id)
		done <- codexQuestionResolution{resolved, err}
	}()
	var sent map[string]string
	select {
	case result := <-done:
		return review.QuestionResolution{Resolved: result.resolved}, result.err
	case <-ctx.Done():
		return review.QuestionResolution{}, ctx.Err()
	case values := <-answers:
		select {
		case result := <-done:
			return review.QuestionResolution{Resolved: result.resolved}, result.err
		default:
		}
		type answerEntry struct {
			Answers []string `json:"answers"`
		}
		payload := make(map[string]answerEntry, len(values))
		for question, text := range values {
			payload[question] = answerEntry{Answers: []string{text}}
		}
		if err := wsjson.Write(ctx, conn, map[string]any{"id": id, "result": map[string]any{"answers": payload}}); err != nil {
			return review.QuestionResolution{}, err
		}
		sent = values
	}
	select {
	case result := <-done:
		return review.QuestionResolution{Resolved: result.resolved, Forwarded: sent}, result.err
	case <-ctx.Done():
		return review.QuestionResolution{}, ctx.Err()
	}
}

func waitCodexQuestionResolution(ctx context.Context, conn *websocket.Conn, thread, turn string, id json.RawMessage) (bool, error) {
	for {
		var message questionRPCMessage
		if err := wsjson.Read(ctx, conn, &message); err != nil {
			return false, err
		}
		var input struct {
			ThreadID  string          `json:"threadId"`
			RequestID json.RawMessage `json:"requestId"`
			Turn      struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(message.Params, &input) != nil || input.ThreadID != thread {
			continue
		}
		switch message.Method {
		case "serverRequest/resolved":
			if bytes.Equal(input.RequestID, id) {
				return true, nil
			}
		case "turn/completed":
			if input.Turn.ID == turn {
				return false, nil
			}
		}
	}
}
