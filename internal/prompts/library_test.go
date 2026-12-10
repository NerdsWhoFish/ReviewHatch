package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditableDefaults(t *testing.T) {
	library := Library{Dir: filepath.Join(t.TempDir(), "prompts")}
	if err := library.Seed(); err != nil {
		t.Fatal(err)
	}
	input := Variables{ReviewID: "review-a", Revision: "revision-1"}
	for _, event := range []Event{ChangesRequested, ReviewFeedback, ApprovedWithNotes, LintIssue, OperationalMessage} {
		rendered, err := library.Render(event, input)
		if err != nil || !strings.Contains(rendered, "review-a") {
			t.Fatalf("%s rendered %q, %v", event, rendered, err)
		}
	}
	path := filepath.Join(library.Dir, "request-changes.md")
	writePrompt(t, path, "Changed {{.ReviewID}} {{range .Comments}}{{.Path}}:{{.Line}} {{.Text}}{{end}}")
	if err := library.Seed(); err != nil {
		t.Fatal(err)
	}
	input.Comments = []Comment{{Path: "main.go", Line: 3, Text: "{{.DoNotEvaluate}}"}}
	rendered, err := library.Render(ChangesRequested, input)
	if err != nil || rendered != "Changed review-a main.go:3 {{.DoNotEvaluate}}" {
		t.Fatalf("custom prompt was not read or preserved: %q, %v", rendered, err)
	}
}

func TestRenderLintFindingFields(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	writePrompt(t, filepath.Join(library.Dir, "linter-issue.md"), "{{range .Findings}}{{.Linter}} {{.File}}:{{.Line}}:{{.Column}} {{.Rule}} {{.Severity}} {{.Message}}{{end}}")
	rendered, err := library.Render(LintIssue, Variables{Findings: []Finding{{
		Linter: "check", File: "main.go", Line: 3, Column: 5, Rule: "format", Severity: "error", Message: "Fix formatting",
	}}})
	if err != nil || rendered != "check main.go:3:5 format error Fix formatting" {
		t.Fatalf("lint result %q, %v", rendered, err)
	}
}

func TestRenderWakeExposesOnlyItsDeliveryAndRenderedFeedback(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	if err := library.Seed(); err != nil {
		t.Fatal(err)
	}
	input := Variables{
		DeliveryID: "delivery-1",
		Feedback:   "Rendered review.",
		SessionID:  "session-private",
		ReviewID:   "review-private",
		Revision:   "revision-private",
		Comments:   []Comment{{Text: "comment-private"}},
		Findings:   []Finding{{Message: "finding-private"}},
		Message:    "message-private",
	}
	if got, err := library.Render(Wake, input); err != nil || !strings.Contains(got, "delivery-1") ||
		!strings.Contains(got, input.Feedback) || strings.Contains(got, "private") {
		t.Fatalf("default wake rendered %q, %v", got, err)
	}
	if got, err := library.Render(Wake, Variables{}); err == nil || got != "" {
		t.Fatalf("wake without delivery ID rendered %q, %v", got, err)
	}
	path := filepath.Join(library.Dir, "wake.md")
	writePrompt(t, path, `{{printf "%+v" .}}`)
	if got, err := library.Render(Wake, input); err != nil || got != "{DeliveryID:delivery-1 Feedback:Rendered review.}" {
		t.Fatalf("wake exposed unexpected variables: %q, %v", got, err)
	}
	writePrompt(t, path, "{{.DeliveryID}}")
	if got, err := library.Render(Wake, input); err == nil || got != "" {
		t.Fatalf("wake omitted feedback: %q, %v", got, err)
	}
}

func TestInvalidOrMissingTemplateFailsClosed(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	if got, err := library.Render(ChangesRequested, Variables{}); err == nil || got != "" || !strings.Contains(err.Error(), "request-changes.md") {
		t.Fatalf("missing template result %q, %v", got, err)
	}
	path := filepath.Join(library.Dir, "request-changes.md")
	writePrompt(t, path, "This prompt is invalid: {{range .Findings}}{{.Message}}{{end}}")
	if got, err := library.Render(ChangesRequested, Variables{}); err == nil || got != "" || !strings.Contains(err.Error(), "request-changes.md") {
		t.Fatalf("wrong event variables rendered %q, %v", got, err)
	}
	writePrompt(t, path, "{{.Message}}")
	if got, err := library.Render(ChangesRequested, Variables{Message: strings.Repeat("m", maxPromptSize+1)}); err == nil || got != "" {
		t.Fatalf("oversized prompt did not fail: length %d, %v", len(got), err)
	}
}

func TestRenderRejectsSymlinkOutsidePromptDir(t *testing.T) {
	library := Library{Dir: t.TempDir()}
	outside := filepath.Join(t.TempDir(), "outside.md")
	writePrompt(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(library.Dir, "request-changes.md")); err != nil {
		t.Fatal(err)
	}
	if got, err := library.Render(ChangesRequested, Variables{}); err == nil || got != "" {
		t.Fatalf("external template rendered %q, %v", got, err)
	}
}

func writePrompt(t *testing.T, name, contents string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
