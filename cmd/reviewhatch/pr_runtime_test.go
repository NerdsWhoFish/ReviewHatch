package main

import (
	"os/exec"
	"runtime"
	"testing"

	"github.com/NerdsWhoFish/ReviewHatch/internal/reviewtools"
)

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

	findings, reasons := runPRLinters(t.Context(), snapshot, []reviewtools.LintProfile{{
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
