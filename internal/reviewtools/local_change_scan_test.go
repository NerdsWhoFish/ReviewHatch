package reviewtools

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func newLocalChangeRepo(t *testing.T, files map[string]string) (string, func(...string)) {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) { runSnapshotGit(t, root, args...) }
	git("init", "-q")
	for name, content := range files {
		writeFixture(t, root, name, content)
	}
	git("add", "--all")
	git("commit", "-qm", "base")
	return root, git
}

func TestCollectLocalChangeIgnoresUnchangedSubmodules(t *testing.T) {
	module := t.TempDir()
	runSnapshotGit(t, module, "init", "-q")
	writeFixture(t, module, "lib.go", "package lib\n")
	runSnapshotGit(t, module, "add", ".")
	runSnapshotGit(t, module, "commit", "-qm", "module")
	root, git := newLocalChangeRepo(t, map[string]string{"app.go": "before\n"})
	git("submodule", "add", "-q", module, "checked-out")
	git("submodule", "add", "-q", module, "uninitialized")
	git("commit", "-qm", "add modules")
	git("submodule", "deinit", "-q", "uninitialized")
	writeFixture(t, root, "app.go", "after\n")

	change, err := CollectLocalChange(t.Context(), root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(change.Files) != 1 || change.Files[0].Path != "app.go" || change.Committed {
		t.Fatalf("unexpected change: %+v", change)
	}

	runSnapshotGit(t, filepath.Join(root, "checked-out"), "commit", "-q", "--allow-empty", "-m", "moved")
	if _, err := CollectLocalChange(t.Context(), root, "HEAD"); err == nil || !strings.Contains(err.Error(), "submodule") {
		t.Fatalf("a moved submodule was not refused: %v", err)
	}
}

func TestCollectLocalChangeValidatesOnlyChangedPaths(t *testing.T) {
	root, _ := newLocalChangeRepo(t, map[string]string{
		"app.go":       "before\n",
		".env.example": "TOKEN=\n",
		"linked.go":    "shared\n",
	})
	if err := os.Link(filepath.Join(root, "linked.go"), filepath.Join(t.TempDir(), "alias")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "app.go", "after\n")
	change, err := CollectLocalChange(t.Context(), root, "HEAD")
	if err != nil || len(change.Files) != 1 || change.Files[0].Path != "app.go" {
		t.Fatalf("unchanged excluded or linked paths blocked the review: %+v (%v)", change, err)
	}

	writeFixture(t, root, ".env.example", "TOKEN=secret\n")
	if _, err := CollectLocalChange(t.Context(), root, "HEAD"); err == nil || !strings.Contains(err.Error(), "excluded") {
		t.Fatalf("a changed excluded path was not refused: %v", err)
	}
}

func TestCollectLocalChangeTreatsSpecialFilesAsAbsent(t *testing.T) {
	root, _ := newLocalChangeRepo(t, map[string]string{"app.go": "before\n", "pipe": "tracked\n"})
	if err := os.Remove(filepath.Join(root, "pipe")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "untracked-pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	change, err := CollectLocalChange(t.Context(), root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(change.Files) != 1 || change.Files[0].Path != "pipe" || change.Files[0].Before == nil || change.Files[0].After != nil {
		t.Fatalf("a pipe over a tracked file should read as its deletion: %+v", change.Files)
	}
}

func TestCollectLocalChangeHonorsOperatorExcludes(t *testing.T) {
	root, _ := newLocalChangeRepo(t, map[string]string{"app.go": "before\n"})
	excludes := filepath.Join(t.TempDir(), "ignore")
	writeFixture(t, filepath.Dir(excludes), "ignore", "*.log\n")
	global := filepath.Join(t.TempDir(), "gitconfig")
	writeFixture(t, filepath.Dir(global), "gitconfig", "[core]\n\texcludesFile = "+excludes+"\n\tfsmonitor = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	writeFixture(t, root, "debug.log", "noise\n")
	writeFixture(t, root, "app.go", "after\n")

	change, err := CollectLocalChange(t.Context(), root, "HEAD")
	if err != nil || len(change.Files) != 1 || change.Files[0].Path != "app.go" {
		t.Fatalf("global excludes were not applied: %+v (%v)", change, err)
	}
}
