package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func subagentLabel(ctx context.Context, socket, root string, event agenthook.Event) string {
	var id string
	if json.Unmarshal(event.AgentID, &id) != nil || id == event.SessionID {
		return ""
	}
	if normalized, err := review.NormalizeSessionName(id); err != nil || normalized != id {
		return ""
	}
	if event.Host == agenthook.Codex {
		if nickname := codexSubagentNickname(ctx, socket, root, event.SessionID, id); nickname != "" {
			return nickname
		}
	}
	var role string
	_ = json.Unmarshal(event.AgentType, &role)
	role, _ = review.NormalizeSessionName(role)
	sum := sha256.Sum256([]byte(event.SessionID + "\x00" + id))
	shortID := hex.EncodeToString(sum[:3])
	if role == "" {
		return shortID
	}
	if label, err := review.NormalizeSessionName(role + " · " + shortID); err == nil {
		return label
	}
	return shortID
}

func codexSubagentNickname(ctx context.Context, socket, root, sessionID, childID string) string {
	deadline, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	client, err := connectCodex(deadline, socket)
	if err != nil {
		return ""
	}
	defer func() { _ = client.conn.CloseNow() }()
	thread, err := client.readThread(review.Session{NativeID: childID, Root: root})
	if err != nil {
		return ""
	}
	return thread.subagentNickname(sessionID)
}

func (thread codexThread) subagentNickname(sessionID string) string {
	var source struct {
		SubAgent struct {
			ThreadSpawn *struct{} `json:"thread_spawn"`
		} `json:"subAgent"`
	}
	if thread.SessionID != sessionID || json.Unmarshal(thread.Source, &source) != nil || source.SubAgent.ThreadSpawn == nil {
		return ""
	}
	name, _ := review.NormalizeSessionName(thread.AgentNickname)
	return name
}
