package reviewtools

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestLanguageDiagnosticsUseFrozenProposal(t *testing.T) {
	needToolSandbox(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		proposed string
		want     bool
	}{
		{"pull", "proposed failure\n", true},
		{"push", "proposed failure\n", true},
		{"push", "valid proposal\n", false},
		{"silent", "valid proposal\n", false},
		{"invalid-pull", "valid proposal\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			const before = "original\n"
			writeFixture(t, root, "example.go", before)
			snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "example.go", Before: new(before), After: &test.proposed}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = snapshot.Close() })
			writeFixture(t, root, "example.go", "live worktree after capture\n")
			profile := LSPProfile{
				Name: "fixture", Files: []string{"**/*.go"}, LanguageID: "go", TimeoutSeconds: 1,
				Command: []string{executable, "-test.run=^TestLSPFixtureProcess$", "--", "lsp-fixture-diagnostic-" + test.name},
			}
			profiles := []LSPProfile{profile}
			navigator := NewNavigator(profiles)
			t.Cleanup(navigator.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			findings, err := navigator.CheckProject(ctx, snapshot, []string{"example.go"}, root, "", profiles)
			if test.name == "invalid-pull" {
				if !errors.Is(err, errInvalidDiagnostics) {
					t.Fatalf("malformed pull diagnosis = %v, %v", findings, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !test.want {
				if len(findings) != 0 {
					t.Fatalf("clean proposal produced findings: %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !findings[0].Blocking || findings[0].Path != "example.go" ||
				findings[0].Line != 1 || findings[0].Column != 3 || findings[0].Rule != "17" {
				t.Fatalf("findings = %+v", findings)
			}
		})
	}
}
