package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

const claudeReviewerVerdictSchema = `{"type":"object","additionalProperties":false,"properties":{"assignmentId":{"type":"string"},"decision":{"type":"string","enum":["approve","deny","undecided"]},"reason":{"type":"string"}},"required":["assignmentId","decision","reason"]}`

func (s *reviewerProcess) startClaude(ctx context.Context, turn review.ReviewerTurn) error {
	if err := checkClaudeReviewerPolicy(ctx); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "reviewhatch-claude-reviewer-")
	if err != nil {
		return errors.New("could not create private reviewer evidence directory")
	}
	s.evidence = dir
	args := []string{
		"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
		"--restricted", "--safe-mode", "--no-session-persistence", "--no-chrome", "--disable-slash-commands",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--disallowedTools", "mcp__*",
		"--permission-mode", "dontAsk", "--permission-prompts", "none", "--include-hook-events",
		"--tools", "Read,Glob,Grep,WebSearch,WebFetch", "--add-dir", dir,
		"--json-schema", claudeReviewerVerdictSchema,
		"--system-prompt", reviewerInstructions + "\n\n" + turn.Profile.Prompt,
	}
	if turn.Profile.Model != "" {
		args = append(args, "--model", turn.Profile.Model)
	}
	if turn.Profile.Effort != "" {
		args = append(args, "--effort", turn.Profile.Effort)
	}
	if err := s.start("claude", s.root, args); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return nil
}

func (s *reviewerProcess) claudeTurn(ctx context.Context, turn review.ReviewerTurn, submit func(decision, reason string) error) error {
	if err := checkClaudeReviewerPolicy(ctx); err != nil {
		return err
	}
	prompt := turn.Prompt
	if turn.EvidencePath != "" {
		path := filepath.Join(s.evidence, "current-review.json")
		defer func() { _ = os.Remove(path) }()
		if err := copyReviewerEvidence(turn.EvidencePath, path); err != nil {
			return errors.New("could not prepare the frozen evidence for Claude")
		}
		prompt = strings.ReplaceAll(prompt, turn.EvidencePath, path)
	}
	prompt += "\n\nSubmit the equivalent of the reviewer command in structured output. Use the current assignment ID with decision approve or deny, and a reason when denying. Use undecided if you cannot reach a verdict."
	message := map[string]any{
		"type": "user", "session_id": "default", "parent_tool_use_id": nil, "client_composed": true,
		"message": map[string]string{"role": "user", "content": prompt},
	}
	if err := s.write(ctx, message); err != nil {
		return err
	}
	for {
		var result struct {
			Type       string                      `json:"type"`
			Subtype    string                      `json:"subtype"`
			IsError    bool                        `json:"is_error"`
			Structured review.ReviewerVerdictInput `json:"structured_output"`
			Tools      []string                    `json:"tools"`
			MCPServers []struct{}                  `json:"mcp_servers"`
		}
		if err := s.read(ctx, &result); err != nil {
			return err
		}
		if result.Type == "system" && result.Subtype == "hook_started" {
			return claudeReviewerRestriction("Claude reported a managed hook in this reviewer session.")
		}
		if result.Type == "system" && result.Subtype == "init" && !claudeReviewerToolsAllowed(result.Tools, len(result.MCPServers)) {
			return claudeReviewerRestriction("Claude reported unexpected tools in this reviewer session.")
		}
		if result.Type != "result" {
			continue
		}
		if result.IsError || result.Subtype != "success" {
			return errors.New("reviewer turn failed in Claude")
		}
		input := result.Structured
		if input.AssignmentID != turn.AssignmentID || (input.Decision != "approve" && input.Decision != "deny") {
			return nil
		}
		if input.Decision == "deny" && strings.TrimSpace(input.Reason) == "" {
			return nil
		}
		return submit(input.Decision, input.Reason)
	}
}

func claudeReviewerToolsAllowed(tools []string, servers int) bool {
	if servers != 0 || len(tools) == 0 {
		return false
	}
	for _, name := range tools {
		switch name {
		case "Read", "Glob", "Grep", "WebSearch", "WebFetch", "StructuredOutput":
		default:
			return false
		}
	}
	return true
}

func copyReviewerEvidence(source, target string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	copy, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(copy, file)
	return errors.Join(copyErr, copy.Close())
}
