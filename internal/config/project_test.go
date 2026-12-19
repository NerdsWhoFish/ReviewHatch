package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectConfigFilenameCompatibility(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, ".reviewhatch.yaml")
	current := filepath.Join(root, ".reviewrabbit.yaml")
	base := Project{DefaultMode: "blocking"}
	if err := os.WriteFile(legacy, []byte("agent:\n  default_mode: non-blocking\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := loadProject(root, base, false)
	if err != nil || project.DefaultMode != "non-blocking" {
		t.Fatalf("legacy config = %+v, %v", project, err)
	}
	if err := os.WriteFile(current, []byte("agent:\n  default_mode: blocking\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err = loadProject(root, base, false)
	if err != nil || project.DefaultMode != "blocking" {
		t.Fatalf("current config = %+v, %v", project, err)
	}
	cfg := Config{IgnoredPaths: []string{legacy, current}}
	if cfg.Ignores(root, legacy) || cfg.Ignores(root, current) {
		t.Fatal("trusted project config edits must remain reviewable")
	}
}

func TestTrustedProjectConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(t.TempDir(), fileName)
	project := filepath.Join(root, ProjectConfigName)
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(project, "agent:\n  default_mode: blocking\ninbox:\n  wrap_lines: false\nignored_paths: [generated]\nlinters: []\n")
	defaults := fmt.Sprintf("agent:\n  default_mode: non-blocking\ntrusted_projects: [%q]\nignored_paths: [.plans]\nlinters:\n  - name: fixture\n    command: [/bin/true]\n    files: ['**/*.txt']\n", root)
	write(global, defaults)
	cfg, err := Load(global)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Project(root); got.DefaultMode != "non-blocking" || len(got.Linters) != 1 || cfg.Ignores(root, filepath.Join(root, "generated", "child")) {
		t.Fatalf("untrusted file changed defaults: %+v", got)
	}
	write(global, defaults+fmt.Sprintf("trusted_project_configs: [%q]\n", root))
	cfg, err = Load(global)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Project(root); got.DefaultMode != "blocking" || len(got.Linters) != 0 || got.WrapLines == nil || *got.WrapLines {
		t.Fatalf("project defaults were not merged: %+v", got)
	}
	if !cfg.Ignores(root, filepath.Join(root, "generated", "child")) ||
		cfg.Ignores(root, filepath.Join(root, "generated-extra", "child")) ||
		cfg.Ignores(root, filepath.Join(root, ".plans", "child")) {
		t.Fatal("project ignores were not applied by component with list replacement")
	}
	write(project, "agent:\n  socket: /tmp/extra.sock\n")
	if _, err := Load(global); err == nil {
		t.Fatal("project config overrode a broker socket")
	}
}

func TestProjectCannotChooseGoBuildCache(t *testing.T) {
	for _, section := range []string{"linters", "language_servers"} {
		t.Run(section, func(t *testing.T) {
			root := t.TempDir()
			data := []byte(section + ": [{goBuildCache: /operator/cache}]\n")
			if err := os.WriteFile(filepath.Join(root, ProjectConfigName), data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadProject(root, Project{DefaultMode: "blocking"}, false); err == nil {
				t.Fatal("project selected an operator build cache")
			}
		})
	}
}
