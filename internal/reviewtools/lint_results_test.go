package reviewtools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLintSeverityFailsClosed(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name     string
		profile  LintProfile
		severity string
		blocking bool
	}{
		{"default error", LintProfile{}, "error", true},
		{"default fatal", LintProfile{}, "fatal", true},
		{"default warning", LintProfile{}, "warning", false},
		{"missing severity", LintProfile{}, "", true},
		{"tool specific", LintProfile{}, "HIGH", true},
		{"numeric", LintProfile{}, "2", true},
		{"declared non-blocking", LintProfile{NonBlockingSeverities: []string{"low", "MEDIUM"}}, "medium", false},
		{"explicit list keeps known levels", LintProfile{BlockingSeverities: []string{"error"}}, "fatal", false},
		{"explicit list blocks style", LintProfile{BlockingSeverities: []string{"error", "style"}}, "style", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile := test.profile
			profile.Name = "demo"
			payload := `[{"path":"app.py","message":"found","severity":"` + test.severity + `"}]`
			findings, err := decodeFindings([]byte(payload), root, root, profile)
			if err != nil || len(findings) != 1 || findings[0].Blocking != test.blocking {
				t.Fatalf("findings = %+v, %v; want blocking %v", findings, err, test.blocking)
			}
		})
	}
}

func TestSARIFLevelsFollowRuleDefaults(t *testing.T) {
	root := t.TempDir()
	payload := `{"runs":[{"tool":{"driver":{"rules":[
		{"id":"by-index","defaultConfiguration":{"level":"error"}},
		{"id":"by-id","defaultConfiguration":{"level":"error"}},
		{"id":"no-default"}
	]}},"results":[
		{"ruleIndex":0,"message":{"text":"index"}},
		{"ruleId":"by-id","message":{"text":"id"}},
		{"rule":{"id":"by-id"},"message":{"text":"reference"}},
		{"ruleId":"no-default","message":{"text":"rule without level"}},
		{"ruleId":"by-id","level":"note","message":{"text":"explicit"}},
		{"ruleId":"by-id","kind":"review","message":{"text":"review"}},
		{"ruleId":"by-id","kind":"pass","message":{"text":"pass"}}
	]}]}`
	findings, err := decodeFindings([]byte(payload), root, root, LintProfile{Name: "sarif", Format: "sarif"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, finding := range findings {
		got = append(got, finding.Message+"="+finding.Severity)
	}
	want := "index=error id=error reference=error rule without level=warning explicit=note review=none"
	if strings.Join(got, " ") != want {
		t.Fatalf("severities = %v, want %s", got, want)
	}
	if !findings[0].Blocking || findings[3].Blocking {
		t.Fatalf("blocking = %+v", findings)
	}
}

func TestLintProfileValidation(t *testing.T) {
	base := LintProfile{Name: "demo", Command: []string{"/bin/true"}, Files: []string{"**/*.go"}}
	for _, test := range []struct {
		name  string
		edit  func(*LintProfile)
		valid bool
	}{
		{"non-blocking list", func(p *LintProfile) { p.NonBlockingSeverities = []string{"low"} }, true},
		{"overlap", func(p *LintProfile) {
			p.BlockingSeverities, p.NonBlockingSeverities = []string{"high"}, []string{"HIGH"}
		}, false},
	} {
		profile := base
		test.edit(&profile)
		if err := ValidateProfiles([]LintProfile{profile}, nil); (err == nil) != test.valid {
			t.Errorf("%s: err = %v", test.name, err)
		}
	}
	server := LSPProfile{Name: "gopls", Command: []string{"/bin/true"}, Files: []string{"**/*.go"}, LanguageID: "go", GoBuildCache: "relative"}
	if err := ValidateProfiles(nil, []LSPProfile{server}); err == nil {
		t.Fatal("accepted a relative language-server goBuildCache")
	}
}

func TestRunLintExitCodesAndFormats(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	writeFixture(t, root, "app.go", "package app\n")
	shell := func(script string) []string { return []string{"/bin/sh", "-c", script} }
	for _, test := range []struct {
		name     string
		profile  LintProfile
		findings int
		kind     string
	}{
		{"clean json", LintProfile{Command: shell(`echo '[]'`)}, 0, ""},
		{"json findings", LintProfile{Command: shell(`echo '[{"path":"app.go","message":"m","severity":"error"}]'; exit 1`)}, 1, ""},
		{"findings status without findings", LintProfile{Command: shell(`echo '[]'; exit 1`)}, 0, "missing_findings"},
		{"unexpected status", LintProfile{Command: shell(`echo '[]'; exit 2`)}, 0, "tool_exit"},
		{"configured status", LintProfile{Command: shell(`echo '[{"path":"app.go","message":"m"}]'; exit 3`), FindingExitCodes: []int{3}}, 1, ""},
		{"invalid json", LintProfile{Command: shell(`echo 'not json'`)}, 0, "invalid_results"},
		{"two documents", LintProfile{Command: shell(`echo '[] []'`)}, 0, "invalid_results"},
		{"sarif", LintProfile{Format: "sarif", Command: shell(`echo '{"runs":[{"results":[{"ruleId":"r","message":{"text":"m"}}]}]}'`)}, 1, ""},
		{"eslint", LintProfile{Format: "eslint", Command: shell(`echo '[{"filePath":"app.go","messages":[{"severity":2,"message":"m","line":1}]}]'; exit 1`)}, 1, ""},
		{"paths", LintProfile{Format: "paths", Command: shell(`echo app.go; exit 1`)}, 1, ""},
		{"locations", LintProfile{Format: "locations", Command: shell(`echo 'app.go:1:2: problem' >&2; exit 1`)}, 1, ""},
		{"output limit", LintProfile{Command: shell(`head -c 3000000 /dev/urandom`)}, 0, "output_limit"},
		{"timeout", LintProfile{Command: shell(`sleep 3`), TimeoutSeconds: 1}, 0, "timeout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile := test.profile
			profile.Name = "fixture"
			findings, err := runLint(t.Context(), root, root, nil, profile, "")
			var failure *checkFailure
			switch {
			case test.kind == "" && err != nil:
				t.Fatalf("unexpected failure %v", err)
			case test.kind != "" && (!errors.As(err, &failure) || failure.CheckFailureKind() != test.kind):
				t.Fatalf("failure = %v, want %s", err, test.kind)
			case len(findings) != test.findings:
				t.Fatalf("findings = %+v, want %d", findings, test.findings)
			}
		})
	}
}

func TestLintSlotWaitIsSeparateFromToolTimeout(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	profile := LintProfile{Name: "fixture", TimeoutSeconds: 1, Command: []string{"/bin/sh", "-c", "sleep 0.6; echo '[]'"}}
	for range cap(toolSlots) {
		toolSlots <- struct{}{}
	}
	go func() {
		time.Sleep(600 * time.Millisecond)
		for range cap(toolSlots) {
			<-toolSlots
		}
	}()
	if _, err := runLint(t.Context(), root, root, nil, profile, ""); err != nil {
		t.Fatalf("lint that waited for a slot then ran within its timeout failed: %v", err)
	}
}

func TestLintFailsClosedOnIncompleteInputs(t *testing.T) {
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, "app.go", "old")
	if err := os.Symlink("app.go", filepath.Join(root, ".lint-settings")); err != nil {
		t.Fatal(err)
	}
	revision := Revision{Root: root, Files: []File{{Path: "app.go", Before: new("old"), After: new("new")}}}
	profile := LintProfile{Name: "fixture", Files: []string{"**/*.go"}, Command: []string{"/bin/sh", "-c", "echo '[]'"}}
	_, err := LintScopedProject(t.Context(), revision, []LintProfile{profile})
	var failure *checkFailure
	if !errors.As(err, &failure) || failure.CheckFailureKind() != "incomplete_snapshot" {
		t.Fatalf("incomplete snapshot = %v", err)
	}
	profile.Files = []string{"**/*.md"}
	if _, err := LintScopedProject(t.Context(), revision, []LintProfile{profile}); err != nil {
		t.Fatalf("unrelated profile failed: %v", err)
	}
}
