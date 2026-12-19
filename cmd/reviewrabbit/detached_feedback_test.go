package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prompts"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func TestDetachedApprovalExplainsRetryInFeedback(t *testing.T) {
	dir := t.TempDir()
	if err := (prompts.Library{Dir: dir}).Seed(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "review-feedback.md"), []byte("Review {{.ReviewID}}{{range .Comments}}\n{{.Text}}{{end}}"), 0600); err != nil {
		t.Fatal(err)
	}
	item := review.Review{Summary: review.Summary{ID: "fixture-review", Status: review.Approved, Detached: true}}
	delivery := review.Delivery{Event: string(prompts.ApprovedWithNotes), Comments: []review.Comment{{Body: "Useful inline note."}}}
	body, err := renderFeedback(dir, review.Session{}, item, delivery)
	if err != nil || !strings.Contains(body, "original edit stayed blocked") ||
		!strings.Contains(body, "submit a new edit") || !strings.Contains(body, "Useful inline note.") {
		t.Fatalf("detached approval feedback: %q, %v", body, err)
	}
}
