package config

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func withinDirectory(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}

func gitWorktreeRoot(cwd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	git := exec.CommandContext(ctx, "git", "--no-optional-locks", "-C", cwd, "rev-parse", "--show-toplevel")
	git.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	output, err := git.Output()
	if err != nil {
		return "", errors.New("working directory is outside a recognized Git worktree")
	}
	root, err := realDirectory(strings.TrimSuffix(string(output), "\n"))
	if err != nil || !withinDirectory(root, cwd) {
		return "", errors.New("git did not return a containing worktree")
	}
	return root, nil
}

// WorkingRoot selects the innermost eligible root for a native hook.
func (cfg Config) WorkingRoot(cwd string) (string, error) {
	directory, err := realDirectory(cwd)
	if err != nil {
		return "", err
	}
	selected := ""
	for _, root := range cfg.TrustedProjects {
		if withinDirectory(root, directory) && len(root) > len(selected) {
			selected = root
		}
	}
	for root := range cfg.projects {
		if withinDirectory(root, directory) && len(root) > len(selected) {
			selected = root
		}
	}
	if cfg.Agent.ReviewGitWorktrees || cfg.Agent.TrustAllDirectories {
		if root, err := gitWorktreeRoot(directory); err == nil && len(root) > len(selected) {
			selected = root
		}
	}
	if selected != "" {
		return selected, nil
	}
	if cfg.Agent.TrustAllDirectories {
		return directory, nil
	}
	return "", errors.New("working directory is outside the configured review scope")
}
