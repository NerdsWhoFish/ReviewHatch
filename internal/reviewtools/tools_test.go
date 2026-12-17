package reviewtools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFixture(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFullSnapshotRequiresKnownHome(t *testing.T) {
	root := t.TempDir()
	for _, home := range []string{"", "relative-home", filepath.Join(root, "absent")} {
		t.Setenv("HOME", home)
		if FullWorkspaceAllowed(root) {
			t.Fatalf("full snapshot allowed with unavailable home %q", home)
		}
	}
	target := filepath.Join(t.TempDir(), "snapshot")
	revision := Revision{Root: root, FilesOnly: true, Files: []File{{Path: "only.txt", After: new("fixture")}}}
	if _, err := CaptureAt(target, revision); err != nil {
		t.Fatalf("bounded files-only capture: %v", err)
	}
}

func TestSnapshotContainmentUsesFilesystemIdentity(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "ReviewHome")
	project := filepath.Join(home, "Workspace")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	alias := filepath.Join(base, "AliasHome")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	testAlias := func(t *testing.T, homeAlias string) {
		t.Helper()
		if FullWorkspaceAllowed(homeAlias) || !FullWorkspaceAllowed(project) {
			t.Fatal("full capture failed to distinguish the home from a project")
		}
		revision := Revision{Root: filepath.Join(homeAlias, "Workspace"), Files: []File{{Path: "only.txt", After: new("fixture")}}}
		if _, err := CaptureAt(filepath.Join(project, "snapshot"), revision); err == nil || !strings.Contains(err.Error(), "outside the project") {
			t.Fatalf("did not reject a nested snapshot destination: %v", err)
		}
	}
	t.Run("symlink", func(t *testing.T) { testAlias(t, alias) })
	t.Run("case alias", func(t *testing.T) {
		caseAlias := filepath.Join(base, "reviewhome")
		if _, err := os.Stat(caseAlias); os.IsNotExist(err) {
			t.Skip("case-sensitive filesystem")
		} else if err != nil {
			t.Fatal(err)
		}
		testAlias(t, caseAlias)
	})
}

func TestFrozenRevision(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "pkg/change.go", "old")
	writeFixture(t, root, "pkg/deleted.go", "deleted")
	writeFixture(t, root, "pkg/unchanged.go", "unchanged")
	writeFixture(t, root, ".env", "secret")
	privateRoot := t.TempDir()
	writeFixture(t, privateRoot, "outside.txt", "outside")
	if err := os.Symlink(filepath.Join(privateRoot, "outside.txt"), filepath.Join(root, "escape.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(privateRoot, "outside.txt"), filepath.Join(root, "linked.go")); err != nil {
		t.Fatal(err)
	}
	revision := Revision{Root: root, Files: []File{
		{Path: "pkg/change.go", Before: new("old"), After: new("new")},
		{Path: "pkg/deleted.go", Before: new("deleted")},
		{Path: "pkg/created.go", After: new("created")},
	}}
	destination := filepath.Join(privateRoot, "snapshot")
	if _, err := CaptureAt(destination, revision); err != nil {
		t.Fatal(err)
	}
	snapshot, err := OpenSnapshot(destination)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "pkg/unchanged.go", "working copy was edited")
	for _, test := range []struct{ side, path, text string }{
		{"before", "pkg/change.go", "old"}, {"after", "pkg/change.go", "new"},
		{"before", "pkg/deleted.go", "deleted"}, {"after", "pkg/created.go", "created"},
		{"before", "pkg/unchanged.go", "unchanged"}, {"after", "pkg/unchanged.go", "unchanged"},
	} {
		value, err := snapshot.ReadFile(test.side, test.path)
		if err != nil || string(value) != test.text {
			t.Errorf("%s %s = %q, %v", test.side, test.path, value, err)
		}
	}
	for _, test := range []struct{ side, path string }{
		{"before", "pkg/created.go"}, {"after", "pkg/deleted.go"}, {"after", "../outside.txt"},
		{"after", ".env"}, {"after", "escape.go"}, {"after", "linked.go"}, {"other", "pkg/unchanged.go"},
	} {
		if _, err := snapshot.ReadFile(test.side, test.path); err == nil {
			t.Errorf("unexpectedly read %s %s", test.side, test.path)
		}
	}
	if err := CheckBaseline(revision); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "pkg/change.go", "stale")
	if err := CheckBaseline(revision); err == nil {
		t.Fatal("accepted stale edit")
	}
	revision.Files = []File{{Path: "escape.go", Before: new("outside"), After: new("new")}}
	if err := CheckBaseline(revision); err == nil {
		t.Fatal("accepted a symlink edit")
	}
}

func needToolSandbox(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			t.Skip("sandbox-exec is unavailable")
		}
	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("bubblewrap is unavailable")
		}
	default:
		t.Skip("no tool sandbox on this platform")
	}
}

func TestPathFindingsAndReadOnlyGoModuleCache(t *testing.T) {
	needToolSandbox(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cache, "fixture.txt", "cached import")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "nested/main.tf", After: new("proposed")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	const check = `
		set -eu
		test "$(cat "$GOMODCACHE/fixture.txt")" = "cached import"
		if (printf changed > "$GOMODCACHE/fixture.txt") 2>/dev/null; then exit 9; fi
		printf '%s\n' "$1"
		exit 3
	`
	profile := LintProfile{
		Name: "format", Files: []string{"**/*.tf"}, Scope: "files", Format: "paths", FindingExitCodes: []int{3},
		Command: []string{"/bin/sh", "-c", check, "lint"}, GoModuleCache: cache,
	}
	findings, err := Lint(t.Context(), snapshot, []LintProfile{profile})
	if err != nil || len(findings) != 1 || findings[0].Path != "nested/main.tf" || !findings[0].Blocking {
		t.Fatalf("path findings %v, error %v", findings, err)
	}
	if _, err := decodeFindings([]byte("../outside.tf\n"), root, root, profile); err == nil {
		t.Fatal("accepted a path outside the snapshot")
	}
}

func TestLintUsesFrozenProjectAndConfiguredFindings(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	writeFixture(t, root, "nested/app.go", "old")
	writeFixture(t, root, "nested/.fixture-lint", "native config")
	writeFixture(t, root, "nested/.env", "secret")
	runtimeRoot := t.TempDir()
	writeFixture(t, runtimeRoot, "shared.txt", "approved runtime data")
	runtimeFile := filepath.Join(runtimeRoot, "shared.txt")
	outside := filepath.Join(t.TempDir(), "outside")
	writeFixture(t, filepath.Dir(outside), filepath.Base(outside), "secret")
	t.Setenv("REVIEWHATCH_FIXTURE_SECRET", "secret")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "nested/app.go", Before: new("old"), After: new("proposed")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	const script = `
set -eu
test "$2" = ./app.go
test "$(cat "$2")" = proposed
test "$(cat .fixture-lint)" = 'native config'
test "$(cat "$3")" = 'approved runtime data'
test -z "${REVIEWHATCH_FIXTURE_SECRET:-}"
test ! -e .env
if cat "$1" >/dev/null 2>&1; then exit 3; fi
if /bin/sh -c 'echo bad >"$1"' fixture "$2" 2>/dev/null; then exit 4; fi
if /bin/sh -c 'echo bad >"$1"' fixture "$3" 2>/dev/null; then exit 4; fi
echo verified >"$TMPDIR/scratch"
printf '%s\n' '{"reports":[{"file":"app.go","start":{"line":2,"col":4},"code":"demo","level":"warning","detail":"first"},{"file":"app.go","level":"error","detail":"second"}]}'
exit 7`
	profile := LintProfile{
		Name: "fixture", Command: []string{"/bin/sh", "-c", script, "fixture", outside, "{files}", runtimeFile}, Files: []string{"**/*.go"},
		RuntimePaths: []string{runtimeRoot},
		ConfigFiles:  []string{".fixture-lint"}, Scope: "files", Format: "json", FindingsPath: "reports", FindingExitCodes: []int{7},
		Fields: map[string]string{"path": "file", "line": "start.line", "column": "start.col", "rule": "code", "severity": "level", "message": "detail"},
	}
	findings, err := Lint(t.Context(), snapshot, []LintProfile{profile})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 || findings[0] != (Finding{Linter: "fixture", Path: "nested/app.go", Line: 2, Column: 4, Rule: "demo", Severity: "warning", Message: "first"}) || !findings[1].Blocking {
		t.Fatalf("unexpected findings %#v", findings)
	}
	profile.Command = []string{"/bin/sh", "-c", `printf '%s\n' '{"reports":[]}'; exit 7`}
	if _, err := Lint(t.Context(), snapshot, []LintProfile{profile}); err == nil {
		t.Fatal("findings status without diagnostics should fail the check")
	}
}

func TestLintResourceBounds(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", After: new("proposed")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	for _, test := range []struct {
		name, script, want string
	}{
		{"output limit", `i=0; while test "$i" -lt 4096; do printf '%1024s' x; i=$((i + 1)); done`, "output exceeded the review limit"},
		{"timeout", `/bin/sleep 10`, "Timed out after 1s"},
		{"unexpected status", `printf 'private-fixture' >&2; exit 3`, "unexpected status 3"},
		{"invalid findings", `printf 'private-fixture'`, "could not read the linter results"},
		{"missing executable", "", "configured executable is unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := time.Now()
			command := []string{"/bin/sh", "-c", test.script}
			if test.script == "" {
				command = []string{filepath.Join(root, "private-fixture")}
			}
			profile := LintProfile{Name: "fixture", Command: command, Files: []string{"**/*.go"}, TimeoutSeconds: 10}
			if test.name == "timeout" {
				profile.TimeoutSeconds = 1
			}
			_, err := Lint(t.Context(), snapshot, []LintProfile{profile})
			var detail interface{ CheckMessage() string }
			if !errors.As(err, &detail) {
				t.Fatalf("missing public check error: %v", err)
			}
			message := detail.CheckMessage()
			if !strings.Contains(message, "Required check fixture could not finish.") || !strings.Contains(message, test.want) {
				t.Errorf("wanted public check error with %q, got %q", test.want, message)
			}
			if strings.Contains(message, "private-fixture") {
				t.Error("private tool data reached the public check error")
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("isolated process exceeded its deadline")
			}
		})
	}
}

func TestNativeLintConfigPrecedence(t *testing.T) {
	if os.Getenv("REVIEWHATCH_TEST_NATIVE") == "" {
		t.Skip("set REVIEWHATCH_TEST_NATIVE to exercise installed Ruff")
	}
	needToolSandbox(t)
	ruff, err := exec.LookPath("ruff")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFixture(t, root, "ruff.toml", "[lint]\nselect = [\"F821\"]\n")
	writeFixture(t, root, "nested/ruff.toml", "[lint]\nselect = [\"F401\"]\n")
	const source = "import math\nprint(undefined)\n"
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.py", After: new(source)}, {Path: "nested/main.py", After: new(source)}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	profile := LintProfile{
		Name: "ruff", Command: []string{ruff, "check", "--no-cache", "--output-format", "json"}, Files: []string{"**/*.py"},
		ConfigFiles: []string{"ruff.toml", "pyproject.toml"}, Scope: "files",
		Fields: map[string]string{"path": "filename", "line": "location.row", "column": "location.column", "rule": "code"},
	}
	findings, err := Lint(t.Context(), snapshot, []LintProfile{profile})
	if err != nil || len(findings) != 2 || findings[0].Path != "main.py" || findings[0].Rule != "F821" ||
		findings[1].Path != "nested/main.py" || findings[1].Rule != "F401" || !findings[0].Blocking || !findings[1].Blocking {
		t.Fatalf("unexpected Ruff findings %#v: %v", findings, err)
	}
}

func TestLinterPathNormalization(t *testing.T) {
	tree := t.TempDir()
	root := filepath.Join(tree, "package")
	for _, test := range []struct{ format, payload string }{
		{"eslint", `[{"filePath":"app.js","messages":[{"ruleId":"demo","severity":2,"message":"found","line":2,"column":3}]}]`},
		{"sarif", `{"runs":[{"results":[{"level":"error","ruleId":"demo","message":{"text":"found"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"app.js"},"region":{"startLine":2,"startColumn":3}}}]}]}]}`},
	} {
		result, err := decodeFindings([]byte(test.payload), tree, root, LintProfile{Name: "demo", Format: test.format})
		if err != nil || len(result) != 1 || result[0] != (Finding{Linter: "demo", Path: "package/app.js", Rule: "demo", Severity: "error", Message: "found", Line: 2, Column: 3, Blocking: true}) {
			t.Errorf("%s = %#v, %v", test.format, result, err)
		}
	}
	if _, err := decodeFindings([]byte(`[{"path":"../../outside.js","message":"found"}]`), tree, root, LintProfile{Name: "demo"}); err == nil {
		t.Fatal("accepted lint result outside snapshot")
	}
}
