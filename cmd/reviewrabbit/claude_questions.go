package main

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func relayClaudeQuestion(ctx context.Context, cfg config.Config, event agenthook.Event) hookResponse {
	input, prompts := claudeQuestionInput(event.ToolInput)
	if len(prompts) == 0 || event.ToolUseID == "" {
		return hookResponse{}
	}
	root, err := trustedWorkingRoot(cfg, event.CWD)
	if err != nil {
		return hookResponse{}
	}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		return hookResponse{}
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	registerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := registerHook(registerCtx, client, event, root); err != nil {
		return hookResponse{}
	}
	body, err := json.Marshal(review.ClaudeQuestionCall{ToolUseID: event.ToolUseID, Prompts: prompts})
	if err != nil {
		return hookResponse{}
	}
	// A held question belongs to one HTTP request. If it fails, let the
	// native prompt open instead of replaying a possibly answered question.
	var answers map[string]string
	if _, err := client.held().attempt(ctx, "questions/claude", body, &answers); err != nil || len(answers) != len(prompts) {
		return hookResponse{}
	}
	byQuestion := make(map[string]string, len(prompts))
	for _, prompt := range prompts {
		if answers[prompt.ID] == "" {
			return hookResponse{}
		}
		byQuestion[prompt.Question] = answers[prompt.ID]
	}
	input["answers"], _ = json.Marshal(byQuestion)
	updated, err := json.Marshal(input)
	if err != nil {
		return hookResponse{}
	}
	return hookResponse{Response: agenthook.Response{ClaudeQuestionInput: updated}}
}

func claudeQuestionInput(raw json.RawMessage) (map[string]json.RawMessage, []review.QuestionPrompt) {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input["answers"] != nil || input["response"] != nil {
		return nil, nil
	}
	var questions []struct {
		Header      string `json:"header"`
		Question    string `json:"question"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			review.QuestionOption
			Preview string `json:"preview"`
		} `json:"options"`
	}
	if json.Unmarshal(input["questions"], &questions) != nil || len(questions) == 0 || len(questions) > 4 {
		return nil, nil
	}
	seen := make(map[string]bool, len(questions))
	prompts := make([]review.QuestionPrompt, 0, len(questions))
	for index, question := range questions {
		// Preserve the native UI for controls the Inbox cannot render and
		// questions Claude could not distinguish in its answer map.
		if question.MultiSelect || seen[question.Question] || len(question.Options) < 2 || len(question.Options) > 4 {
			return nil, nil
		}
		seen[question.Question] = true
		prompt := review.QuestionPrompt{
			ID: strconv.Itoa(index), Header: question.Header, Question: question.Question, IsOther: true,
		}
		for _, option := range question.Options {
			if option.Preview != "" {
				return nil, nil
			}
			prompt.Options = append(prompt.Options, option.QuestionOption)
		}
		prompts = append(prompts, prompt)
	}
	return input, prompts
}
