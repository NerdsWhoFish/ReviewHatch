package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGlobalReviewScopes(t *testing.T) {
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(path, "checkout")
	sub := filepath.Join(root, "nested")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", root, "init", "-q")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, output)
	}
	cfg := Config{}
	if _, err := cfg.WorkingRoot(sub); err == nil {
		t.Fatal("default configuration enrolled an unlisted Git worktree")
	}
	cfg.Agent.ReviewGitWorktrees = true
	t.Setenv("GIT_WORK_TREE", path)
	t.Setenv("GIT_DIR", filepath.Join(root, ".git"))
	if got, err := cfg.WorkingRoot(sub); err != nil || got != root {
		t.Fatalf("worktree for nested path: %q, %v", got, err)
	}
	if got, err := cfg.AuthorizedRoot(root); err != nil || got != root {
		t.Fatalf("exact worktree root: %q, %v", got, err)
	}
	for _, directory := range []string{sub, path} {
		if _, err := cfg.AuthorizedRoot(directory); err == nil {
			t.Fatalf("authorized a directory that is not a worktree root: %s", directory)
		}
	}
	cfg.Agent.TrustAllDirectories = true
	if got, err := cfg.WorkingRoot(path); err != nil || got != path {
		t.Fatalf("non-Git working directory: %q, %v", got, err)
	}
	if got, err := cfg.AuthorizedRoot(path); err != nil || got != path {
		t.Fatalf("non-Git review root: %q, %v", got, err)
	}
	cfg.TrustedProjects = []string{sub}
	if got, err := cfg.WorkingRoot(sub); err != nil || got != sub {
		t.Fatalf("explicit nested trusted root: %q, %v", got, err)
	}
}
