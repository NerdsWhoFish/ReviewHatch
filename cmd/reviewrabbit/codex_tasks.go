package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func publishCodexTasks(ctx context.Context, client agentClient, event agenthook.Event) {
	var input struct {
		Plan []review.Task `json:"plan"`
	}
	if len(event.ToolInput) > 24<<10 || json.Unmarshal(event.ToolInput, &input) != nil || input.Plan == nil {
		return
	}
	for i := range input.Plan {
		if input.Plan[i].Status == "in_progress" {
			input.Plan[i].Status = "inProgress"
		}
	}
	publish, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = client.send(publish, "tasks", review.TaskUpdate{ToolUseID: event.ToolUseID, Tasks: input.Plan}, nil)
}
