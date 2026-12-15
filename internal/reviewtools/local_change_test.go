package reviewtools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectLocalChangeDoesNotRunGitFilters(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) { runSnapshotGit(t, root, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	writeFixture(t, root, ".gitattributes", "*.txt filter=fixture\n")
	writeFixture(t, root, "tracked.txt", "before\n")
	git("add", ".")
	git("commit", "-m", "base")
	git("config", "filter.fixture.clean", "touch filter-ran; cat")
	writeFixture(t, root, "tracked.txt", "after\n")
	got, err := CollectLocalChange(t.Context(), root, "main")
	if err != nil || len(got.Files) != 1 || got.Files[0].After == nil || *got.Files[0].After != "after\n" {
		t.Fatalf("unexpected local change: %+v (%v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "filter-ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("collecting local changes ran a clean filter: %v", err)
	}
}

func TestCollectLocalChangeIncludesCommittedAndWorkingTreeChanges(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) { runSnapshotGit(t, root, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	writeFixture(t, root, "tracked.txt", "base\n")
	writeFixture(t, root, "removed.txt", "remove me\n")
	writeFixture(t, root, "staged.txt", "base staging\n")
	writeFixture(t, root, ".gitignore", "scratch.txt\n")
	git("add", ".")
	git("commit", "-m", "base")
	git("switch", "-c", "topic")
	writeFixture(t, root, "tracked.txt", "committed\n")
	git("commit", "-am", "branch change")
	writeFixture(t, root, "tracked.txt", "working tree\n")
	writeFixture(t, root, "staged.txt", "staged\n")
	git("add", "staged.txt")
	if err := os.Remove(filepath.Join(root, "removed.txt")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "new.txt", "untracked\n")
	if err := os.Chmod(filepath.Join(root, "new.txt"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "scratch.txt", "ignored\n")
	writeFixture(t, root, "binary", "left\x00right")

	change, err := CollectLocalChange(t.Context(), root, "main")
	if err != nil {
		t.Fatal(err)
	}
	if change.Committed || len(change.Files) != 5 {
		t.Fatalf("unexpected local change: committed=%t, files=%d", change.Committed, len(change.Files))
	}
	files := make(map[string]File)
	for _, file := range change.Files {
		files[file.Path] = file
	}
	tracked := files["tracked.txt"]
	if tracked.Before == nil || *tracked.Before != "base\n" || tracked.After == nil || *tracked.After != "working tree\n" {
		t.Fatalf("wrong comparison for tracked file: %+v", tracked)
	}
	if removed := files["removed.txt"]; removed.Before == nil || removed.After != nil {
		t.Fatalf("wrong deletion: %+v", removed)
	}
	if added := files["new.txt"]; added.Before != nil || added.After == nil || *added.After != "untracked\n" {
		t.Fatalf("wrong addition: %+v", added)
	}
	if change.Notes["new.txt"] != "Executable bit set." {
		t.Fatalf("executable addition did not record its mode: %+v", change.Notes)
	}
	if binary := files["binary"]; binary.After == nil || !strings.Contains(*binary.After, "SHA-256:") {
		t.Fatalf("wrong binary summary: %+v", binary)
	}
	git("add", "--all")
	git("commit", "-m", "finish approved contents")
	committed, err := CollectLocalChange(t.Context(), root, "main")
	if err != nil || !committed.Committed || len(committed.Files) != len(change.Files) {
		t.Fatalf("could not verify the committed change: %+v (%v)", committed, err)
	}
}
