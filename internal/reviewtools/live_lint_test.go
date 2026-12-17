package reviewtools

import "testing"

func TestLiveLintChecksCurrentBatchIncludingDeletions(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	writeFixture(t, root, "first.go", "first\n")
	writeFixture(t, root, "second.go", "second\n")
	revision := Revision{Root: root, Files: []File{
		{Path: "first.go"}, {Path: "second.go"}, {Path: "removed.go"},
	}}
	live, err := ReadLintTargets(t.Context(), revision)
	if err != nil {
		t.Fatal(err)
	}
	profile := LintProfile{
		Name: "fixture", Files: []string{"**/*.go"},
		Command: []string{"/bin/sh", "-ec",
			"grep -q '^first$' first.go && grep -q '^second$' second.go && test ! -e removed.go && echo '[]'"},
	}
	findings, err := LintScopedProject(t.Context(), live, []LintProfile{profile})
	if err != nil || len(findings) != 0 {
		t.Fatalf("batch lint failed: %+v, %v", findings, err)
	}
	writeFixture(t, root, "first.go", "changed while linting\n")
	if err := CheckBaseline(live); err == nil {
		t.Fatal("the live batch accepted a later workspace change")
	}
}
