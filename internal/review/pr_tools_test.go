package review

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

func TestPRAdvisoryRerunClearsPreviousResults(t *testing.T) {
	revision := prFixture("a", prsource.File{Path: "main.go", Identity: "first", After: new("package main\n")})
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR:        func(context.Context, string) (prsource.Revision, error) { return revision, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	submission, err := s.SubmitPR(t.Context(), newTestAgent(t, s, "a"), localPRRequest("review"))
	if err != nil {
		t.Fatal(err)
	}
	id := submission.Files[0].ID
	initial, err := s.Review(id)
	if err != nil {
		t.Fatal(err)
	}
	key := pullRequestKey(revision.RepositoryID, revision.Ref.Number)
	snapshot := initial.PullRequest.SnapshotKey
	s.savePRTools(t.Context(), key, snapshot, "main.go", AdvisoryToolsResult{
		NavigationReady: true,
		Findings:        []Finding{{Path: "main.go", Line: 1, Message: "previous finding"}},
		Reason:          "A linter could not finish.",
	})
	before, err := s.Review(id)
	if err != nil || len(before.Findings) != 1 || before.PullRequest.ToolError == "" {
		t.Fatalf("expected previous findings and failure: %+v, %v", before, err)
	}

	s.savePRTools(t.Context(), key, snapshot, "main.go", AdvisoryToolsResult{NavigationReady: true, Findings: []Finding{}})
	after, err := s.Review(id)
	if err != nil || !after.PullRequest.NavigationReady || len(after.Findings) != 0 || after.PullRequest.ToolError != "" {
		t.Fatalf("clean rerun retained an error or finding: %+v, %v", after, err)
	}
}
