package reviewtools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runSnapshotGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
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
	makeLargeSnapshotInput(t, root, "module/generated.cfg")
	_, err := LintScopedProject(t.Context(), revision, []LintProfile{profile})
	var limit *inputLimitError
	if !errors.As(err, &limit) || !strings.Contains(limit.CheckMessage(), "8 MiB per-file") ||
		!strings.Contains(limit.CheckMessage(), "project-go") {
		t.Fatalf("missing required input error: %v", err)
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
