package reviewtools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func captureProjectLint(t *testing.T, root string) *Snapshot {
	t.Helper()
	revision := Revision{Root: root, Files: []File{{Path: "main.go", Before: new("package main\n"), After: new("package main // changed\n")}}}
	profile := LintProfile{Name: "vet", Files: []string{"**/*.go"}, Scope: "project"}
	inputs, err := lintSnapshotInputs(t.Context(), revision, profile, []string{"main.go"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := capture(revision, inputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	return snapshot
}

func TestProjectLintSnapshotRecordsOmittedInputs(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "main.go", "package main\n")
	writeFixture(t, root, "lint.yml", "rules: strict\n")
	if err := os.Symlink("lint.yml", filepath.Join(root, ".linter.yml")); err != nil {
		t.Fatal(err)
	}
	makeLargeSnapshotInput(t, root, "testdata/huge.txt")

	snapshot := captureProjectLint(t, root)
	reasons, err := snapshot.OmittedInputs()
	if err != nil || !slices.Equal(reasons, []InputOmission{OmittedLinked, OmittedOversized}) {
		t.Fatalf("omitted inputs: %v (%v)", reasons, err)
	}
	failure := CheckFailure("vet", snapshot.requireLintInputs(LintProfile{Name: "vet"}))
	var kind interface{ CheckFailureKind() string }
	var message interface{ CheckMessage() string }
	if !errors.As(failure, &kind) || kind.CheckFailureKind() != "incomplete_snapshot" || !errors.As(failure, &message) {
		t.Fatalf("an incomplete snapshot did not fail the check closed: %v", failure)
	}
	for _, want := range []string{"vet", "symbolic or hard links", "over the snapshot limits", "contextFiles"} {
		if !strings.Contains(message.CheckMessage(), want) {
			t.Fatalf("message %q lacks %q", message.CheckMessage(), want)
		}
	}
}

func TestCompleteProjectLintSnapshotPasses(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "main.go", "package main\n")
	writeFixture(t, root, "lint.yml", "rules: strict\n")
	if err := captureProjectLint(t, root).requireLintInputs(LintProfile{Name: "vet"}); err != nil {
		t.Fatalf("a complete snapshot failed: %v", err)
	}
}
