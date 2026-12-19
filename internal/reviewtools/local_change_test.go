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

func TestLocalChangeSnapshotUsesReviewedFilesAndVerifiedContext(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) { runSnapshotGit(t, root, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	writeFixture(t, root, "changed.go", "before\n")
	writeFixture(t, root, "same.go", "unchanged\n")
	writeFixture(t, root, "moved.go", "at merge base\n")
	writeFixture(t, root, "removed.go", "deleted\n")
	writeFixture(t, root, "binary.go", "before\x00binary")
	writeFixture(t, root, "oversized.go", "oversized context")
	if err := os.Truncate(filepath.Join(root, "oversized.go"), maxSourceFile+1); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "base")
	writeFixture(t, root, "changed.go", "reviewed\n")
	writeFixture(t, root, "added.go", "added\n")
	writeFixture(t, root, "binary.go", "after\x00binary")
	if err := os.Remove(filepath.Join(root, "removed.go")); err != nil {
		t.Fatal(err)
	}
	change, err := CollectLocalChange(t.Context(), root, "main")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "changed.go", "edited after collection\n")
	writeFixture(t, root, "moved.go", "edited after collection\n")
	snapshot, err := CaptureLocalChangeSnapshot(t.Context(), filepath.Join(t.TempDir(), "snapshot"), root, change)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.NavigationLimited() {
		t.Fatal("missing navigation limit for context that could not be verified")
	}
	for _, tc := range []struct{ side, path, want string }{
		{"old", "changed.go", "before\n"},
		{"new", "changed.go", "reviewed\n"},
		{"old", "same.go", "unchanged\n"},
		{"new", "same.go", "unchanged\n"},
		{"old", "moved.go", "at merge base\n"},
		{"new", "moved.go", "at merge base\n"},
		{"old", "removed.go", "deleted\n"},
		{"new", "added.go", "added\n"},
	} {
		data, err := snapshot.ReadFile(tc.side, tc.path)
		if err != nil || string(data) != tc.want {
			t.Errorf("%s %s: got %q (%v), want %q", tc.side, tc.path, data, err, tc.want)
		}
	}
	for _, tc := range []struct{ side, path string }{
		{"old", "binary.go"}, {"new", "binary.go"}, {"old", "oversized.go"}, {"new", "oversized.go"},
		{"old", "added.go"}, {"new", "removed.go"},
	} {
		if _, err := snapshot.ReadFile(tc.side, tc.path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s %s entered the snapshot: %v", tc.side, tc.path, err)
		}
	}
}

func TestLocalChangeReportsHeldEditRecoveryArtifacts(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) { runSnapshotGit(t, root, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	writeFixture(t, root, "src/main.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "base")
	writeFixture(t, root, "src/main.txt", "changed\n")
	writeFixture(t, root, "src/.reviewhatch-apply-fixture/original", "retained workspace contents")
	change, err := CollectLocalChange(t.Context(), root, "main")
	if err == nil || !strings.Contains(err.Error(), "recovery artifacts need attention") || len(change.Files) != 0 {
		t.Fatalf("expected private recovery artifact to stop full-change review, got %+v (%v)", change, err)
	}
}
