package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type AgentReviewProfile struct {
	Name           string `yaml:"name"`
	Description    string `yaml:"description,omitempty"`
	Enabled        bool   `yaml:"enabled,omitempty"`
	Harness        string `yaml:"harness"`
	Model          string `yaml:"model"`
	Effort         string `yaml:"effort"`
	Prompt         string `yaml:"prompt"`
	MaxTurns       int    `yaml:"max_turns"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
}

var (
	reviewerName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reviewerOption = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)
)

func normalizeAgentReviews(profiles []AgentReviewProfile) error {
	if len(profiles) > 32 {
		return errors.New("agent_reviews: expected at most 32 profiles")
	}
	seen := make(map[string]bool, len(profiles))
	for index := range profiles {
		profile := &profiles[index]
		if !reviewerName.MatchString(profile.Name) {
			return fmt.Errorf("agent_reviews[%d].name: expected a lowercase identifier with up to 64 characters", index)
		}
		if seen[profile.Name] {
			return fmt.Errorf("agent_reviews[%d].name: duplicate reviewer name", index)
		}
		seen[profile.Name] = true
		profile.Description = strings.TrimSpace(profile.Description)
		if len(profile.Description) > 240 || strings.ContainsRune(profile.Description, 0) {
			return fmt.Errorf("agent_reviews[%d].description: expected text up to 240 bytes", index)
		}
		if profile.Harness != "codex" && profile.Harness != "claude" {
			return fmt.Errorf("agent_reviews[%d].harness: expected codex or claude", index)
		}
		if profile.Model != "" && !reviewerOption.MatchString(profile.Model) {
			return fmt.Errorf("agent_reviews[%d].model: expected a model identifier", index)
		}
		if profile.Effort != "" && !reviewerOption.MatchString(profile.Effort) {
			return fmt.Errorf("agent_reviews[%d].effort: expected an effort identifier", index)
		}
		if strings.TrimSpace(profile.Prompt) == "" || strings.ContainsRune(profile.Prompt, 0) || len(profile.Prompt) > 32<<10 {
			return fmt.Errorf("agent_reviews[%d].prompt: expected nonempty text no larger than 32 KiB", index)
		}
		if profile.MaxTurns == 0 {
			profile.MaxTurns = 3
		}
		if profile.TimeoutSeconds == 0 {
			profile.TimeoutSeconds = 120
		}
		if profile.MaxTurns < 1 || profile.MaxTurns > 10 {
			return fmt.Errorf("agent_reviews[%d].max_turns: expected an integer from 1 to 10", index)
		}
		if profile.TimeoutSeconds < 1 || profile.TimeoutSeconds > 1800 {
			return fmt.Errorf("agent_reviews[%d].timeout_seconds: expected an integer from 1 to 1800", index)
		}
	}
	return nil
}
