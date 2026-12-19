package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket/wsjson"
)

const (
	asyncQuestionTool = "request_user_input_async"
	asyncReplyStart   = "<send_user_message_question_reply>"
	asyncReplyEnd     = "</send_user_message_question_reply>"
)

type codexAsyncItem struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Delivery  string `json:"delivery"`
	Questions []struct {
		Title    string   `json:"title"`
		Options  []string `json:"options"`
		IsSecret bool     `json:"isSecret"`
	} `json:"questions"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type codexAsyncReply struct {
	QuestionItemID string `json:"questionItemId"`
	Question       string `json:"question"`
	Answer         string `json:"answer"`
}

type codexAsyncQuestion struct {
	threadID string
	call     review.NativeQuestionCall
	item     *codexAsyncItem
	replies  map[string]string
	closed   bool
}

func (q *codexAsyncQuestion) takeItem(turn string, item codexAsyncItem) {
	if turn == q.call.TurnID && item.ID == q.call.ToolUseID && item.Type == "agentMessage" && item.Delivery == "async" {
		q.item = &item
	}
}

func (q *codexAsyncQuestion) observe(message questionRPCMessage) {
	if message.Method != "item/completed" && message.Method != "thread/closed" {
		return
	}
	var event struct {
		ThreadID string         `json:"threadId"`
		TurnID   string         `json:"turnId"`
		Item     codexAsyncItem `json:"item"`
	}
	if json.Unmarshal(message.Params, &event) != nil || event.ThreadID != q.threadID {
		return
	}
	if message.Method == "thread/closed" {
		q.closed = true
		return
	}
	q.takeItem(event.TurnID, event.Item)
	if event.Item.Type == "userMessage" && len(event.Item.Content) == 1 && event.Item.Content[0].Type == "text" {
		q.collectReplies(event.Item.Content[0].Text)
	}
}

func asyncQuestionItemID(toolUseID string, index int) string {
	id, _ := json.Marshal([]any{asyncQuestionTool, toolUseID, index})
	return string(id)
}

func (q *codexAsyncQuestion) collectReplies(text string) {
	text, ok := strings.CutPrefix(strings.TrimSpace(text), asyncReplyStart)
	if !ok {
		return
	}
	text, ok = strings.CutSuffix(text, asyncReplyEnd)
	if !ok {
		return
	}
	var replies []codexAsyncReply
	if json.Unmarshal([]byte(text), &replies) != nil {
		var reply codexAsyncReply
		if json.Unmarshal([]byte(text), &reply) != nil {
			return
		}
		replies = []codexAsyncReply{reply}
	}
	for _, reply := range replies {
		var parts []json.RawMessage
		var index int
		if json.Unmarshal([]byte(reply.QuestionItemID), &parts) != nil || len(parts) != 3 ||
			json.Unmarshal(parts[2], &index) != nil || index < 0 ||
			reply.QuestionItemID != asyncQuestionItemID(q.call.ToolUseID, index) {
			continue
		}
		q.replies[strconv.Itoa(index)] = reply.Answer
	}
}

func (q *codexAsyncQuestion) prompts() []review.QuestionPrompt {
	prompts := make([]review.QuestionPrompt, 0, len(q.item.Questions))
	for i, question := range q.item.Questions {
		if question.IsSecret {
			return nil
		}
		prompt := review.QuestionPrompt{ID: strconv.Itoa(i), Header: fmt.Sprintf("Question %d", i+1), Question: question.Title, IsOther: true}
		seen := make(map[string]bool)
		for _, option := range question.Options {
			if !seen[option] {
				prompt.Options = append(prompt.Options, review.QuestionOption{Label: option})
				seen[option] = true
			}
		}
		prompts = append(prompts, prompt)
	}
	return prompts
}

func (q *codexAsyncQuestion) complete(prompts []review.QuestionPrompt) bool {
	for _, prompt := range prompts {
		if _, exists := q.replies[prompt.ID]; !exists {
			return false
		}
	}
	return true
}

type codexSavedItem struct {
	TurnID      string         `json:"turnId"`
	Item        codexAsyncItem `json:"item"`
	CompletedAt *int64         `json:"completedAtMs"`
}

// completedCodexItems recovers a question whose events passed before the
// watcher subscribed. Older app servers reject the method, which reads as none.
func completedCodexItems(client *codexRPC, threadID string, call review.NativeQuestionCall) ([]codexSavedItem, error) {
	var saved struct {
		Data []codexSavedItem `json:"data"`
	}
	err := client.call("thread/items/read", map[string]any{
		"threadId": threadID, "turnId": call.TurnID, "itemIds": []string{call.ToolUseID},
	}, &saved)
	var rejected *codexRPCError
	if err != nil && !errors.As(err, &rejected) {
		return nil, err
	}
	completed := saved.Data[:0]
	for _, entry := range saved.Data {
		if entry.CompletedAt != nil {
			completed = append(completed, entry)
		}
	}
	return completed, nil
}

func (q *codexAsyncQuestion) attach(client *codexRPC, session review.Session) error {
	if _, err := client.readThread(session); err != nil {
		return err
	}
	if err := client.resume(q.threadID, q.observe); err != nil {
		return err
	}
	if q.item == nil && !q.closed {
		saved, err := completedCodexItems(client, q.threadID, q.call)
		if err != nil {
			return err
		}
		for _, entry := range saved {
			q.takeItem(entry.TurnID, entry.Item)
		}
	}
	for q.item == nil && !q.closed {
		var message questionRPCMessage
		if err := wsjson.Read(client.ctx, client.conn, &message); err != nil {
			return err
		}
		q.observe(message)
	}
	return nil
}

func watchCodexAsyncQuestion(ctx context.Context, socket string, session review.Session,
	call review.NativeQuestionCall, publish review.PublishQuestion) (review.QuestionResolution, error) {
	attach, cancelAttach := context.WithTimeout(ctx, 12*time.Second)
	defer cancelAttach()
	client, err := connectCodex(attach, socket)
	if err != nil {
		return review.QuestionResolution{}, err
	}
	defer func() { _ = client.conn.CloseNow() }()
	question := codexAsyncQuestion{threadID: session.NativeID, call: call, replies: make(map[string]string)}
	if err := question.attach(client, session); err != nil || question.closed {
		return review.QuestionResolution{}, err
	}
	prompts := question.prompts()
	if len(prompts) == 0 || question.complete(prompts) {
		return review.QuestionResolution{}, nil
	}
	answers := publish(prompts)
	if answers == nil {
		return review.QuestionResolution{}, nil
	}
	listen, cancelListen := context.WithCancel(ctx)
	defer cancelListen()
	messages := make(chan questionRPCMessage)
	disconnected := make(chan error, 1)
	go func() {
		for {
			var message questionRPCMessage
			if err := wsjson.Read(listen, client.conn, &message); err != nil {
				disconnected <- err
				return
			}
			select {
			case messages <- message:
			case <-listen.Done():
				return
			}
		}
	}()
	for {
		select {
		case err := <-disconnected:
			return review.QuestionResolution{}, err
		case message := <-messages:
			question.observe(message)
			if question.closed || question.complete(prompts) {
				return review.QuestionResolution{Resolved: !question.closed}, nil
			}
		case values := <-answers:
			return question.sendAnswers(ctx, socket, session, prompts, values)
		case <-ctx.Done():
			return review.QuestionResolution{}, ctx.Err()
		}
	}
}

func (q *codexAsyncQuestion) sendAnswers(ctx context.Context, socket string, session review.Session,
	prompts []review.QuestionPrompt, answers map[string]string) (review.QuestionResolution, error) {
	replies := make([]codexAsyncReply, 0, len(prompts))
	for i, prompt := range prompts {
		if existing, ok := q.replies[prompt.ID]; ok {
			answers[prompt.ID] = existing
			continue
		}
		replies = append(replies, codexAsyncReply{
			QuestionItemID: asyncQuestionItemID(q.call.ToolUseID, i), Question: prompt.Question, Answer: answers[prompt.ID],
		})
	}
	raw, err := json.Marshal(replies)
	if err != nil {
		return review.QuestionResolution{}, err
	}
	delivery, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	client, err := connectCodex(delivery, socket)
	if err != nil {
		return review.QuestionResolution{}, err
	}
	defer func() { _ = client.conn.CloseNow() }()
	thread, err := client.readThread(session)
	if err != nil {
		return review.QuestionResolution{}, err
	}
	if thread.Status.Type == "notLoaded" {
		return review.QuestionResolution{}, errors.New("codex question thread is closed")
	}
	text := asyncReplyStart + "\n" + string(raw) + "\n" + asyncReplyEnd
	sum := sha256.Sum256([]byte(q.threadID + "\x00" + q.call.TurnID + "\x00" + q.call.ToolUseID))
	id := hex.EncodeToString(sum[:16])
	if thread.Status.Type == "active" {
		err := client.call("turn/steer", map[string]any{
			"threadId": q.threadID, "expectedTurnId": q.call.TurnID, "clientUserMessageId": id,
			"input": []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}},
		}, nil)
		if err == nil {
			return review.QuestionResolution{Resolved: true, Forwarded: answers}, nil
		}
		var rejected *codexRPCError
		if !errors.As(err, &rejected) {
			return review.QuestionResolution{}, err
		}
	}
	if queueCodexFeedback(client, session, review.Feedback{ID: id, Text: text}) != "delivered" {
		return review.QuestionResolution{}, errors.New("codex did not confirm the queued answer")
	}
	return review.QuestionResolution{Resolved: true, Forwarded: answers}, nil
}
