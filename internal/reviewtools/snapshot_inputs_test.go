package reviewtools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/gittest"
)

func TestMain(m *testing.M) {
	os.Exit(gittest.Main(m))
}

func runSnapshotGit(t *testing.T, root string, args ...string) {
	t.Helper()
	gittest.Run(t, root, args...)
}

func makeLargeSnapshotInput(t *testing.T, root, name string) {
	t.Helper()
	writeFixture(t, root, name, "")
	if err := os.Truncate(filepath.Join(root, name), maxSourceFile+1); err != nil {
		t.Fatal(err)
	}
}

func TestFileScopedLintUsesProposedIgnoredFileAndConfig(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, ".gitignore", "build/\nignored.md\nlint.cfg\n")
	writeFixture(t, root, "lint.cfg", "config\n")
	makeLargeSnapshotInput(t, root, "build/generated.md")
	makeLargeSnapshotInput(t, root, "unrelated.md")
	runSnapshotGit(t, root, "add", "unrelated.md")
	revision := Revision{Root: root, Files: []File{
		{Path: "ignored.md", After: new("proposed\n")},
		{Path: "unrelated.txt", After: new("not a lint input\n")},
		{Path: "lint.cfg", Before: new("config\n"), After: new("new config\n")},
	}}
	profile := LintProfile{
		Name: "markdown", Files: []string{"**/*.md"}, Scope: "files",
		ConfigFiles: []string{"lint.cfg"},
		Command: []string{"/bin/sh", "-ec",
			"grep -q '^new config$' lint.cfg && test -f ignored.md && " +
				"test ! -e unrelated.md && test ! -e unrelated.txt && echo '[]'"},
	}
	if _, err := LintScopedProject(t.Context(), revision, []LintProfile{profile}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectLintReservesSpaceForDeclaredInputs(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, ".gitignore", "module/cache/\nmodule/generated.cfg\n")
	writeFixture(t, root, "module/go.mod", "module example.test/context\n")
	writeFixture(t, root, "module/unchanged.go", "package context\n")
	writeFixture(t, root, "module/generated.cfg", "required\n")
	makeLargeSnapshotInput(t, root, "module/cache/ignored.go")
	makeLargeSnapshotInput(t, root, "module/large.bin")
	makeLargeSnapshotInput(t, root, "other/large.go")
	runSnapshotGit(t, root, "add", "module/large.bin", "other/large.go")
	revision := Revision{Root: root, Files: []File{
		{Path: "module/changed.go", After: new("package context\n")},
	}}
	profile := LintProfile{
		Name: "project-go", Files: []string{"**/*.go"}, Scope: "project",
		RootMarkers: []string{"go.mod"}, ContextFiles: []string{"generated.cfg"},
		Command: []string{"/bin/sh", "-ec", "test -f go.mod && test -f unchanged.go && " +
			"test -f generated.cfg && test -f changed.go && test ! -e large.bin && test ! -d cache && echo '[]'"},
	}
	if _, err := LintScopedProject(t.Context(), revision, []LintProfile{profile}); err != nil {
		t.Fatal(err)
	}
	undeclared := profile
	undeclared.ContextFiles = nil
	_, err := LintScopedProject(t.Context(), revision, []LintProfile{undeclared})
	var incomplete *incompleteInputsError
	if !errors.As(err, &incomplete) {
		t.Fatalf("missing oversized optional input error: %v", err)
	}
	makeLargeSnapshotInput(t, root, "module/generated.cfg")
	_, err = LintScopedProject(t.Context(), revision, []LintProfile{profile})
	var limit *inputLimitError
	if !errors.As(err, &limit) || !strings.Contains(limit.CheckMessage(), "8 MiB per-file") ||
		!strings.Contains(limit.CheckMessage(), "project-go") {
		t.Fatalf("missing required input error: %v", err)
	}
}

func TestProjectInputsInSubmodule(t *testing.T) {
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	module := filepath.Join(root, "backend")
	runSnapshotGit(t, root, "init", "-q", "--separate-git-dir", filepath.Join(root, ".git", "backend"), "backend")
	writeFixture(t, module, "go.mod", "module example.test/backend\n")
	writeFixture(t, module, "go.sum", "tracked\n")
	writeFixture(t, module, "db/neighbor.go", "package db\n")
	runSnapshotGit(t, module, "add", ".")
	runSnapshotGit(t, module, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "module")
	runSnapshotGit(t, root, "add", "backend")
	writeFixture(t, module, ".gitignore", "go.sum\nignored.go\n")
	writeFixture(t, module, "go.sum", "working tree\n")
	writeFixture(t, module, "db/new.go", "package db\n")
	writeFixture(t, module, "db/ignored.go", "package db\n")
	writeFixture(t, module, "db/lint.cfg", "config\n")
	writeFixture(t, module, "db/.env", "excluded\n")
	writeFixture(t, root, "parent.go", "package parent\n")

	target := "backend/db/change.go"
	revision := Revision{Root: root, Files: []File{{Path: target, After: new("package db\n")}}}
	for _, tc := range []struct {
		name    string
		markers []string
		want    string
		absent  string
	}{
		{"module root", []string{"go.mod"}, "backend/go.sum", "parent.go"},
		{"below module root", []string{"lint.cfg"}, "backend/db/lint.cfg", "backend/go.sum"},
		{"workspace root", nil, "parent.go", "backend/db/.env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := LintProfile{
				Name: "go", Scope: "project", Files: []string{"**/*.go"},
				RootMarkers: tc.markers, ContextFiles: []string{"**/*"},
			}
			inputs, err := lintSnapshotInputs(t.Context(), revision, profile, []string{target})
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := capture(revision, inputs)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = snapshot.Close() }()
			for _, name := range []string{target, "backend/db/neighbor.go", "backend/db/new.go", tc.want} {
				data, err := snapshot.ReadFile("after", name)
				if err != nil {
					t.Errorf("missing %s: %v", name, err)
				} else if name == "backend/go.sum" && string(data) != "working tree\n" {
					t.Errorf("stale go.sum: %q", data)
				}
			}
			for _, name := range []string{"backend/.git", "backend/db/ignored.go", tc.absent} {
				if _, err := os.Lstat(filepath.Join(snapshot.directory, "after", name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("expected %s to be absent, got %v", name, err)
				}
			}
		})
	}
}

func TestOptionalNavigationNeverBlocksTheDiff(t *testing.T) {
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, ".gitignore", "ignored.go\ntracked.go\n")
	writeFixture(t, root, "ignored.go", "package sample\n")
	writeFixture(t, root, "tracked.go", "package sample\n")
	runSnapshotGit(t, root, "add", "-f", "tracked.go")
	makeLargeSnapshotInput(t, root, "asset.bin")
	revision := Revision{Root: root, Files: []File{{Path: "new.go", After: new("package sample\n")}}}
	dest := filepath.Join(t.TempDir(), "snapshot")
	snapshot, err := CaptureForReview(t.Context(), dest, revision, []LSPProfile{{Files: []string{"**/*.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tracked.go", "new.go"} {
		if _, err := snapshot.ReadFile("after", name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"ignored.go", "asset.bin"} {
		if _, err := snapshot.ReadFile("after", name); err == nil {
			t.Fatalf("unexpected snapshot input %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, incompleteNavigation)); err != nil {
		t.Fatalf("missing navigation limit marker: %v", err)
	}
}
