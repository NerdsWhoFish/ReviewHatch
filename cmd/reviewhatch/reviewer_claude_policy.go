package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const maxClaudePolicyBytes = 2 << 20

type claudeReviewerRestriction string

func (reason claudeReviewerRestriction) Error() string              { return string(reason) }
func (reason claudeReviewerRestriction) ReviewerSkipReason() string { return string(reason) }

const errClaudeReviewerPolicy = claudeReviewerRestriction("Claude reviewer could not verify read-only operation with active or unreadable managed policy.")

// Claude's restricted and safe modes preserve organization policy, including
// managed hooks and plugins. Check locally inspectable policy before spawning
// the process or furnishing evidence. Server-managed policy is host trust.
func checkClaudeReviewerPolicy(ctx context.Context) error {
	directory := "/etc/claude-code"
	if runtime.GOOS == "darwin" {
		directory = "/Library/Application Support/ClaudeCode"
		if err := checkClaudeManagedPreferences(ctx); err != nil {
			return err
		}
	}
	if err := checkClaudeManagedFile(filepath.Join(directory, "managed-settings.json")); err != nil {
		return err
	}
	if err := checkClaudeManagedFile(filepath.Join(directory, "managed-mcp.json")); err != nil {
		return err
	}
	dropIns := filepath.Join(directory, "managed-settings.d")
	files, err := os.ReadDir(dropIns)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errClaudeReviewerPolicy
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".json") {
			if err := checkClaudeManagedFile(filepath.Join(dropIns, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkClaudeManagedFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errClaudeReviewerPolicy
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return errClaudeReviewerPolicy
	}
	data, err := io.ReadAll(io.LimitReader(file, maxClaudePolicyBytes+1))
	if err != nil {
		return errClaudeReviewerPolicy
	}
	return checkClaudeManagedSettings(data)
}

func checkClaudeManagedPreferences(ctx context.Context) error {
	base := "/Library/Managed Preferences"
	const domain = "com.anthropic.claudecode.plist"
	paths := []string{filepath.Join(base, domain)}
	if current, err := user.Current(); err == nil {
		paths = append(paths, filepath.Join(base, current.Username, domain))
	}
	for _, path := range paths {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return errClaudeReviewerPolicy
		}
		data, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", path).Output()
		if err != nil {
			return errClaudeReviewerPolicy
		}
		if err := checkClaudeManagedSettings(data); err != nil {
			return err
		}
	}
	return nil
}

func checkClaudeManagedSettings(data []byte) error {
	var settings struct {
		Hooks             map[string][]json.RawMessage `json:"hooks"`
		EnabledPlugins    map[string]bool              `json:"enabledPlugins"`
		MCPServers        map[string]json.RawMessage   `json:"mcpServers"`
		ManagedMCPServers map[string]json.RawMessage   `json:"managedMcpServers"`
		PolicyHelper      json.RawMessage              `json:"policyHelper"`
	}
	if len(data) > maxClaudePolicyBytes || json.Unmarshal(data, &settings) != nil ||
		len(settings.MCPServers) != 0 || len(settings.ManagedMCPServers) != 0 || len(settings.PolicyHelper) != 0 {
		return errClaudeReviewerPolicy
	}
	for _, hooks := range settings.Hooks {
		if len(hooks) != 0 {
			return errClaudeReviewerPolicy
		}
	}
	for _, enabled := range settings.EnabledPlugins {
		if enabled {
			return errClaudeReviewerPolicy
		}
	}
	return nil
}
