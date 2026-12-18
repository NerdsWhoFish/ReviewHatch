package reviewtools

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The fixture tool reports "private" without a shared cache and "seen" when an
// earlier run left its marker there.
const cacheProbeScript = `if [ -z "${GOLANGCI_LINT_CACHE:-}" ]; then
  echo '[{"path":"app.go","message":"private"}]'; exit 1
fi
test "$GOFLAGS" = -trimpath && test -d "$GOCACHE"
mkdir -p "$GOLANGCI_LINT_CACHE"
if [ -e "$GOLANGCI_LINT_CACHE/seen" ]; then
  echo '[{"path":"app.go","message":"seen"}]'; exit 1
fi
touch "$GOLANGCI_LINT_CACHE/seen"
echo '[]'`

func cacheProbe(t *testing.T, revision Revision, profile LintProfile) string {
	t.Helper()
	findings, err := LintScopedProject(t.Context(), revision, []LintProfile{profile})
	if err != nil {
		t.Fatal(err)
	}
	switch len(findings) {
	case 0:
		return "fresh"
	case 1:
		return findings[0].Message
	}
	t.Fatalf("unexpected findings: %+v", findings)
	return ""
}

func TestLintCachePersistsOnlyForLiveOrSourceOnlyInputs(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, "go.mod", "module example.test/cache\n")
	writeFixture(t, root, "app.go", "package cache\n")
	writeFixture(t, root, ".golangci.yml", "version: \"2\"\n")
	cache := filepath.Join(t.TempDir(), "tool-cache")
	profile := LintProfile{Name: "probe", Files: []string{"**/*.go"}, RootMarkers: []string{"go.mod"},
		Command: []string{"/bin/sh", "-ec", cacheProbeScript}}
	source := Revision{Root: root, ToolCache: cache, Files: []File{
		{Path: "app.go", Before: new("package cache\n"), After: new("package cache\n\nvar edited = 1\n")},
	}}

	if got := cacheProbe(t, source, profile); got != "fresh" {
		t.Fatalf("first source-only run: %s", got)
	}
	if got := cacheProbe(t, source, profile); got != "seen" {
		t.Fatalf("a source-only proposal did not reuse the project cache: %s", got)
	}
	config := source
	config.Files = append(config.Files, File{Path: ".golangci.yml", Before: new("version: \"2\"\n"), After: new("plugins: evil\n")})
	if got := cacheProbe(t, config, profile); got != "private" {
		t.Fatalf("a pending config change reached the shared cache: %s", got)
	}
	declared := profile
	declared.Files = []string{"**/*.go", "**/*.yml"}
	declared.ConfigFiles = []string{".golangci.yml"}
	if got := cacheProbe(t, Revision{Root: root, ToolCache: cache, Files: config.Files[1:]}, declared); got != "private" {
		t.Fatalf("a pending change to a declared config file reached the shared cache: %s", got)
	}
	live, err := ReadLintTargets(t.Context(), Revision{Root: root, ToolCache: cache, Files: []File{{Path: "app.go"}, {Path: ".golangci.yml"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := cacheProbe(t, live, profile); got != "seen" {
		t.Fatalf("live content did not reuse the project cache: %s", got)
	}
	renamed := profile
	renamed.Name = "other"
	if got := cacheProbe(t, source, renamed); got != "fresh" {
		t.Fatalf("a different profile shared the cache: %s", got)
	}
	source.ToolCache = ""
	if got := cacheProbe(t, source, profile); got != "private" {
		t.Fatalf("a run without a tool cache directory used one: %s", got)
	}
	markers, err := filepath.Glob(filepath.Join(cache, "lint", "*", "golangci-lint", "seen"))
	if err != nil || len(markers) != 2 {
		t.Fatalf("expected one cache per profile under the tool cache: %v, %v", markers, err)
	}
}

func TestPruneLintCachesDropsIdleProjectsDaily(t *testing.T) {
	base := t.TempDir()
	now := time.Now()
	idle, active := filepath.Join(base, "idle"), filepath.Join(base, "active")
	for _, directory := range []string{idle, active} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(idle, now.Add(-15*24*time.Hour), now.Add(-15*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	lastLintCachePrune.Store(0)
	pruneLintCaches(base, now)
	if _, err := os.Stat(idle); !os.IsNotExist(err) {
		t.Fatal("an idle project cache survived pruning")
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatal("an active project cache was pruned")
	}
	if err := os.Chtimes(active, now.Add(-15*24*time.Hour), now.Add(-15*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pruneLintCaches(base, now.Add(time.Hour))
	if _, err := os.Stat(active); err != nil {
		t.Fatal("pruning ran again within a day")
	}
}

func TestTrimGoBuildCacheDropsEntriesUnusedForFiveDays(t *testing.T) {
	directory := t.TempDir()
	now := time.Now()
	old := now.Add(-6 * 24 * time.Hour)
	write := func(name string, modified time.Time) string {
		t.Helper()
		path := filepath.Join(directory, name)
		writeFixture(t, directory, name, "x")
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := []string{write("ab/stale-a", old), write("ff/stale-d", old)}
	kept := []string{write("ab/recent-a", now.Add(-4*24*time.Hour)), write("ab/other", old), write("README", old)}
	trimGoBuildCache(directory, now)
	for _, path := range stale {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("an entry unused for six days survived: %s", path)
		}
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("trim removed %s", path)
		}
	}
	again := write("cd/stale-a", old)
	trimGoBuildCache(directory, now.Add(time.Hour))
	if _, err := os.Stat(again); err != nil {
		t.Fatal("the cache was trimmed twice within a day")
	}
}

func TestLintSnapshotLeavesBeforeTreeEmpty(t *testing.T) {
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, "go.mod", "module example.test/after\n")
	writeFixture(t, root, "unchanged.go", "package after\n")
	writeFixture(t, root, "changed.go", "package after\n")
	revision := Revision{Root: root, Files: []File{{Path: "changed.go", Before: new("package after\n"), After: new("package after // edited\n")}}}
	profile := LintProfile{Name: "after", Files: []string{"**/*.go"}, RootMarkers: []string{"go.mod"}, Command: []string{"/usr/bin/true"}}
	inputs, err := lintSnapshotInputs(t.Context(), revision, profile, []string{"changed.go"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := capture(revision, inputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	before, _ := snapshot.tree("before")
	if entries, err := os.ReadDir(before); err != nil || len(entries) != 0 {
		t.Fatalf("lint snapshot wrote a before tree: %v, %v", entries, err)
	}
	for name, want := range map[string]string{"unchanged.go": "package after\n", "changed.go": "package after // edited\n", "go.mod": "module example.test/after\n"} {
		data, err := snapshot.ReadFile("after", name)
		if err != nil || string(data) != want {
			t.Fatalf("after/%s = %q, %v", name, data, err)
		}
	}
}
