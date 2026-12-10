package reviewtools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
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
		{"after", ".env"}, {"after", "escape.go"}, {"other", "pkg/unchanged.go"},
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

func TestLintUsesFrozenProjectAndConfiguredFindings(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	writeFixture(t, root, "nested/app.go", "old")
	writeFixture(t, root, "nested/.fixture-lint", "native config")
	writeFixture(t, root, "nested/.env", "secret")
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
test -z "${REVIEWHATCH_FIXTURE_SECRET:-}"
test ! -e .env
if cat "$1" >/dev/null 2>&1; then exit 3; fi
if /bin/sh -c 'echo bad >"$1"' fixture "$2" 2>/dev/null; then exit 4; fi
echo verified >"$TMPDIR/scratch"
printf '%s\n' '{"reports":[{"file":"app.go","start":{"line":2,"col":4},"code":"demo","level":"warning","detail":"first"},{"file":"app.go","level":"error","detail":"second"}]}'
exit 7`
	profile := LintProfile{
		Name: "fixture", Command: []string{"/bin/sh", "-c", script, "fixture", outside, "{files}"}, Files: []string{"**/*.go"},
		ConfigFiles: []string{".fixture-lint"}, Scope: "files", Format: "json", FindingsPath: "reports", FindingExitCodes: []int{7},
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
