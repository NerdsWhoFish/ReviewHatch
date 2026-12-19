package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func TestScopedLintUsesTheOwningModule(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(root, "module")
	if err := os.Mkdir(module, 0700); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{"go.mod": "module example.test/test\n", "helper.go": "package test\n"} {
		if err := os.WriteFile(filepath.Join(module, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	profile := reviewtools.LintProfile{
		Name: "module-check", Scope: "project", Files: []string{"main.go"}, RootMarkers: []string{"go.mod"}, RequireRootMarker: true, Format: "paths",
		Command: []string{"/bin/sh", "-ec", "test -f go.mod && test -f helper.go && test -f main.go || exit 5; echo main.go; exit 1"},
	}
	cfg := config.Config{DataDir: filepath.Join(root, "data"), TrustedProjects: []string{module}, Agent: config.Agent{TrustAllDirectories: true}, Linters: []reviewtools.LintProfile{profile}}
	revision := reviewtools.Revision{Root: root, FilesOnly: true, Files: []reviewtools.File{
		{Path: "module/main.go", After: new("package test\n")}, {Path: "config.txt", After: new("new\n")},
	}}
	findings, err := lintScopedEdit(t.Context(), cfg, module, revision)
	if err != nil || len(findings) != 1 || !findings[0].Blocking || findings[0].Path != "module/main.go" {
		t.Fatalf("scoped module lint: %+v, %v", findings, err)
	}
	cfg.TrustedProjects = nil
	if _, err := lintScopedEdit(t.Context(), cfg, module, revision); err == nil || !strings.Contains(err.Error(), "trusted project") {
		t.Fatalf("ran project lint without its workspace: %v", err)
	}
	if err := os.Remove(filepath.Join(module, "go.mod")); err != nil {
		t.Fatal(err)
	}
	if findings, err := lintScopedEdit(t.Context(), cfg, module, revision); err != nil || len(findings) != 0 {
		t.Fatalf("standalone file incorrectly required a module: %+v, %v", findings, err)
	}
}

func TestScopedStandaloneChecksInspectEveryChangedFile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(root, "nested", ".fixture-config")
	if err := os.WriteFile(configFile, []byte("rules"), 0600); err != nil {
		t.Fatal(err)
	}
	revision := reviewtools.Revision{Root: root, FilesOnly: true, Files: []reviewtools.File{
		{Path: "first.txt", After: new("one")}, {Path: "nested/second.txt", After: new("two")},
	}}
	profile := reviewtools.LintProfile{Name: "standalone", Scope: "files", Files: []string{"**/*.txt"}, ConfigFiles: []string{".fixture-config"}, Command: []string{"/bin/echo", "[]"}}
	for range 2 {
		if _, err := reviewtools.LintScopedProject(t.Context(), revision, []reviewtools.LintProfile{profile}); err == nil || !strings.Contains(err.Error(), "trusted project") {
			t.Fatalf("skipped standalone file configuration: %v", err)
		}
		slices.Reverse(revision.Files)
	}
	if err := os.Remove(configFile); err != nil {
		t.Fatal(err)
	}
	profile.Command = []string{"/bin/sh", "-c", "echo '[]'"}
	if _, err := reviewtools.LintScopedProject(t.Context(), revision, []reviewtools.LintProfile{profile}); err != nil {
		t.Fatalf("ordinary standalone file lint: %v", err)
	}
}

func TestProtectedDirectoryMatchesItsPhysicalPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configRoot := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(configRoot, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "logical")
	if err := os.Symlink(configRoot, alias); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: filepath.Join(alias, "data")}
	if allowedReviewPath(cfg, filepath.Join(configRoot, "data", "new-file")) == nil {
		t.Fatal("allowed canonical form of private data path")
	}
	if allowedReviewPath(cfg, filepath.Join(root, "new-file")) != nil {
		t.Fatal("unrelated file was excluded")
	}
	project := filepath.Join(root, "project")
	nested := filepath.Join(project, "operator")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	operator := filepath.Join(root, "operator-link")
	if err := os.Symlink(nested, operator); err != nil {
		t.Fatal(err)
	}
	if inside, err := reviewpath.ContainsDirectory(project, filepath.Join(operator, "new", "data")); !inside || err != nil {
		t.Fatalf("missed nested private directory under project: %t, %v", inside, err)
	}
}
