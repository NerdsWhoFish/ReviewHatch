package reviewtools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocationFindings(t *testing.T) {
	root := t.TempDir()
	input := []byte("Summary: 3 issues\n" +
		"nested space/a.md:4 error MD012/no-multiple-blanks Multiple consecutive blank lines\n" +
		"./nested space/b.lua:1:7: error[undefined_variable]: missing_global is not defined\n" +
		"./nested space/c.yml:2:1: [warning] missing document start (document-start)\n" +
		"./nested space/d.zsh:3: parse error near end of file\n")
	findings, err := decodeFindings(input, root, root, LintProfile{Name: "test", Format: "locations"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{Linter: "test", Path: "nested space/a.md", Line: 4, Rule: "MD012", Severity: "error", Message: "Multiple consecutive blank lines", Blocking: true},
		{Linter: "test", Path: "nested space/b.lua", Line: 1, Column: 7, Rule: "undefined_variable", Severity: "error", Message: "missing_global is not defined", Blocking: true},
		{Linter: "test", Path: "nested space/c.yml", Line: 2, Column: 1, Rule: "document-start", Severity: "warning", Message: "missing document start"},
		{Linter: "test", Path: "nested space/d.zsh", Line: 3, Severity: "error", Message: "parse error near end of file", Blocking: true},
	}
	if !slices.Equal(findings, want) {
		t.Fatalf("findings = %+v, want %+v", findings, want)
	}
	if _, err := decodeFindings([]byte("../outside.zsh:1: parse error"), root, root, LintProfile{Format: "locations"}); err == nil {
		t.Fatal("accepted a finding outside the snapshot")
	}
}

func TestLintGroupSelection(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a.sh":        "#!/bin/sh\n",
		"b.BASH":      "#!/usr/bin/env -S zsh\n",
		"c.zsh":       "print hello\n",
		"loose.go":    "package loose\n",
		"pkg/go.mod":  "module local.example/package\n",
		"pkg/pkg.go":  "package pkg\n",
		"pkg/deleted": "",
	}
	for name, contents := range files {
		if contents == "" {
			continue
		}
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	changed := []string{"a.sh", "b.BASH", "c.zsh", "loose.go", "pkg/pkg.go", "pkg/deleted"}
	patterns := []string{"**/*.[sS][hH]", "**/*.[bB][aA][sS][hH]", "**/*.zsh"}
	sh := lintGroups(root, changed, LintProfile{Files: patterns, Scope: "files", Shell: "sh"})
	if !slices.Equal(sh[root], []string{"./a.sh"}) {
		t.Fatalf("sh files = %v", sh)
	}
	zsh := lintGroups(root, changed, LintProfile{Files: patterns, Scope: "file", Shell: "zsh"})
	if !slices.Equal(zsh[root], []string{"./b.BASH", "./c.zsh"}) {
		t.Fatalf("zsh files = %v", zsh)
	}
	goLint := lintGroups(root, changed, LintProfile{
		Files: []string{"**/*.go"}, Scope: "project", RootMarkers: []string{"go.mod"}, RequireRootMarker: true,
	})
	if len(goLint) != 1 || !slices.Equal(goLint[filepath.Join(root, "pkg")], []string{"./pkg.go"}) {
		t.Fatalf("Go files by module = %v", goLint)
	}
}

func TestLocationLinterReadsBothOutputStreams(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profile := LintProfile{
		Name:    "sh",
		Command: []string{"/bin/sh", "-c", "printf 'a.sh:2: issue from stdout\\n'; printf 'a.sh:3: issue from stderr\\n' >&2; exit 1"},
		Format:  "locations",
	}
	findings, err := runLint(t.Context(), root, root, nil, profile, "")
	if err != nil || len(findings) != 2 || findings[0].Line != 2 || findings[1].Line != 3 {
		t.Fatalf("findings = %+v, error = %v", findings, err)
	}
}
