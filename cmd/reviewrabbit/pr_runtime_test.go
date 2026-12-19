package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prompts"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func TestPRQuestionFeedbackKeepsOriginalIntentAfterApproval(t *testing.T) {
	dir := t.TempDir()
	if err := (prompts.Library{Dir: dir}).Seed(); err != nil {
		t.Fatal(err)
	}
	const template = `{{range .Comments}}{{.Path}}:{{.Line}}-{{.EndLine}} ({{.Side}}): {{.Text}}{{end}}`
	if err := os.WriteFile(filepath.Join(dir, "review-feedback.md"), []byte(template), 0600); err != nil {
		t.Fatal(err)
	}
	pr := review.PullRequest{URL: "https://github.com/owner/repo/pull/7", Head: strings.Repeat("a", 40), Path: "review.go"}
	item := review.Review{
		Summary:     review.Summary{Status: review.Approved, Reason: "Local decision: approved."},
		PullRequest: &pr,
	}
	delivery := review.Delivery{Event: review.PRQuestionEvent, Comments: []review.Comment{
		{Path: pr.Path, Side: "old", Line: 3, EndLine: 5, Body: "Why was this removed?"},
	}}
	body, err := renderFeedback(dir, review.Session{}, item, delivery)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{pr.URL, pr.Head, "wait for a separate review decision", "review.go:3-5 (old): Why was this removed?"} {
		if !strings.Contains(body, want) {
			t.Errorf("question feedback missing %q: %q", want, body)
		}
	}
	if strings.Contains(body, item.Reason) {
		t.Fatalf("question picked up a later decision: %q", body)
	}
}

func TestPRLintKeepsReviewedLineFindingsAdvisory(t *testing.T) {
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("lint test requires Bubblewrap")
		}
	}
	const name = "main.go"
	snapshot, err := reviewtools.Capture(reviewtools.Revision{
		Root:      t.TempDir(),
		FilesOnly: true,
		Files:     []reviewtools.File{{Path: name, After: new("package main\nvar value int\n")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })

	findings, reasons := runAdvisoryLinters(t.Context(), snapshot, []reviewtools.LintProfile{{
		Name: "test-lint", Scope: "project", Files: []string{"**/*.go"}, Format: "locations",
		Command: []string{
			"/usr/bin/printf", "%s\n", "main.go:2:1: error: reviewed line", "unrelated.go:1:1: error: unrelated file",
		},
	}}, []string{name})
	if len(reasons) != 0 || len(findings) != 1 || len(findings[name]) != 1 {
		t.Fatalf("findings escaped the reviewed file: %+v, %v", findings, reasons)
	}
	finding := findings[name][0]
	if finding.Blocking || finding.Path != name || finding.Line != 2 || finding.Severity != "error" {
		t.Fatalf("expected the original finding with advisory status: %+v", finding)
	}
}
