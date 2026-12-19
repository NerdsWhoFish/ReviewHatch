package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testGlobalReviewer = `agent_reviews:
  - name: adversarial
    harness: codex
    model: gpt-6.3-astra
    effort: low
    prompt: |
      Review the frozen change.
`

const testLocalReviewer = `agent_reviews:
  - name: maintainability
    description: '  Evaluate package boundaries and test coverage.  '
    enabled: true
    harness: claude
    model: sonnet
    prompt: Review the design and tests.
    max_turns: 2
    timeout_seconds: 90
`

func TestGlobalAgentReviews(t *testing.T) {
	path := filepath.Join(t.TempDir(), fileName)
	writeAgentReviewConfig(t, path, testGlobalReviewer)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.AgentReviews) != 1 {
		t.Fatalf("global reviewers: %+v", cfg.AgentReviews)
	}
	want := AgentReviewProfile{
		Name: "adversarial", Harness: "codex", Model: "gpt-6.3-astra", Effort: "low",
		Prompt: "Review the frozen change.\n", MaxTurns: 3, TimeoutSeconds: 120,
	}
	if got := cfg.AgentReviews[0]; got != want {
		t.Fatalf("profile %+v, want %+v", got, want)
	}
}

func TestAgentReviewProfilesRejectInvalidConfiguration(t *testing.T) {
	for _, test := range []struct {
		name, original, replacement, field string
	}{
		{"name", "adversarial", "has spaces", "name"},
		{"harness", "harness: codex", "harness: shell", "harness"},
		{"description", "harness: codex", "harness: codex\n    description: " + strings.Repeat("x", 241), "description"},
		{"model", "model: gpt-6.3-astra", "model: --unsafe", "model"},
		{"effort", "effort: low", "effort: 'low high'", "effort"},
		{"prompt", "Review the frozen change.", "  ", "prompt"},
		{"turns", "effort: low", "max_turns: 11", "max_turns"},
		{"timeout", "effort: low", "timeout_seconds: -1", "timeout_seconds"},
		{"duplicate", "Review the frozen change.\n", "Review the frozen change.\n  - name: adversarial\n    harness: codex\n    prompt: duplicate\n", "name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fileName)
			writeAgentReviewConfig(t, path, strings.Replace(testGlobalReviewer, test.original, test.replacement, 1))
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "."+test.field+":") {
				t.Fatalf("expected invalid %s, got %v", test.field, err)
			}
		})
	}
}

func TestProjectAgentReviewAuthorizationAndInheritance(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(t.TempDir(), fileName)
	project := filepath.Join(root, ProjectConfigName)
	base := testGlobalReviewer + fmt.Sprintf("trusted_projects: [%q]\ntrusted_project_configs: [%q]\n", root, root)
	trust := fmt.Sprintf("trusted_agent_review_configs: [%q]\n", root)

	for _, test := range []struct {
		name, globalConfig, projectConfig, reviewer string
	}{
		{"unauthorized", base, testLocalReviewer, "adversarial"},
		{"override", base + trust, testLocalReviewer, "maintainability"},
		{"inherit", base + trust, "ignored_paths: [generated]\n", "adversarial"},
		{"clear", base + trust, "agent_reviews: []\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			writeAgentReviewConfig(t, global, test.globalConfig)
			writeAgentReviewConfig(t, project, test.projectConfig+"inbox:\n  wrap_lines: false\n")
			cfg, err := Load(global)
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Project(root)
			if got.WrapLines == nil || *got.WrapLines {
				t.Fatal("ordinary project settings were ignored")
			}
			if test.reviewer == "" {
				if len(got.AgentReviews) != 0 {
					t.Fatalf("explicit empty list inherited profiles: %+v", got.AgentReviews)
				}
				return
			}
			if len(got.AgentReviews) != 1 || got.AgentReviews[0].Name != test.reviewer {
				t.Fatalf("project reviewers: %+v", got.AgentReviews)
			}
			if test.name == "override" {
				profile := got.AgentReviews[0]
				if profile.MaxTurns != 2 || profile.TimeoutSeconds != 90 {
					t.Fatalf("limits not preserved: %+v", profile)
				}
				if profile.Description != "Evaluate package boundaries and test coverage." {
					t.Fatalf("description not loaded: %q", profile.Description)
				}
				if !profile.Enabled {
					t.Fatal("project reviewer default was ignored")
				}
				if cfg.AgentReviews[0].Name != "adversarial" {
					t.Fatal("project override modified global profiles")
				}
			}
		})
	}

	writeAgentReviewConfig(t, global, fmt.Sprintf("trusted_projects: [%q]\n", root)+trust)
	if _, err := Load(global); err == nil || !strings.Contains(err.Error(), "trusted_agent_review_configs") {
		t.Fatalf("review authorization without project config trust: %v", err)
	}
}

func writeAgentReviewConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
