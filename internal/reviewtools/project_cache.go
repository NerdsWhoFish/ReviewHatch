package reviewtools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// A project cache unused for this long is dropped. The tools trim their own
// unused entries sooner.
const projectCacheIdle = 14 * 24 * time.Hour

// Go refreshes an entry's mtime at most hourly, hence the extra hour.
const goCacheUnused = 5*24*time.Hour + time.Hour

var lastProjectCachePrune atomic.Int64

// Each kind keeps separate project caches. See ADR 0011.
const (
	lintCacheKind = "lint"
	lspCacheKind  = "lsp"
)

// lintCacheFor returns the persistent cache directory a profile may write for
// this revision, or "" when the run keeps a private cache.
func lintCacheFor(project Revision, profile LintProfile, now time.Time) (string, error) {
	if project.ToolCache == "" || !sharedLintCacheAllowed(project, profile) {
		return "", nil
	}
	return projectCache(project.ToolCache, lintCacheKind, project.Root, profile.Name, profile.Command, profile.RuntimePaths, now)
}

func projectCache(toolCache, kind, root, profile string, command, runtimePaths []string, now time.Time) (string, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	identity, err := json.Marshal([]any{resolved, profile, command, runtimePaths})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(identity)
	if err := os.MkdirAll(filepath.Join(toolCache, kind), 0700); err != nil {
		return "", err
	}
	toolCache, err = filepath.EvalSymlinks(toolCache)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(toolCache, kind, hex.EncodeToString(digest[:16]))
	if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return "", errors.New("project cache is not a directory")
	}
	if err := os.Chtimes(directory, now, now); err != nil {
		return "", err
	}
	pruneProjectCaches(toolCache, now)
	trimGoBuildCache(filepath.Join(directory, "go-build"), now)
	return directory, nil
}

// cmd/go skips its own trim for go list, the only Go command these tools run,
// so this applies the same rule: entries unused for five days go.
func trimGoBuildCache(directory string, now time.Time) {
	marker := filepath.Join(directory, "reviewhatch-trim")
	if info, err := os.Stat(marker); err == nil && now.Sub(info.ModTime()) < 24*time.Hour {
		return
	}
	if err := os.WriteFile(marker, nil, 0600); err != nil || os.Chtimes(marker, now, now) != nil {
		return
	}
	cutoff := now.Add(-goCacheUnused)
	for index := range 256 {
		subdir := filepath.Join(directory, fmt.Sprintf("%02x", index))
		entries, err := os.ReadDir(subdir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, "-a") && !strings.HasSuffix(name, "-d") {
				continue
			}
			if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(subdir, name))
			}
		}
	}
}

// Pending config can load plugins that poison entries later runs trust.
func sharedLintCacheAllowed(project Revision, profile LintProfile) bool {
	if project.LiveLint {
		return true
	}
	for _, file := range project.Files {
		if !matches(profile.Files, file.Path) {
			return false
		}
		for _, name := range profile.ConfigFiles {
			if file.Path == name || strings.HasSuffix(file.Path, "/"+name) {
				return false
			}
		}
	}
	return true
}

// The before side was live when captured. A language server does not run
// project code, but a profile's tool might, so pending non-source changes stay
// private as they do for lint.
func navigationCacheAllowed(snapshot *Snapshot, side string, profile LSPProfile) bool {
	if side == "before" {
		return true
	}
	changed, err := snapshot.changedPaths()
	if err != nil {
		return false
	}
	for _, name := range changed {
		if !matches(profile.Files, name) {
			return false
		}
	}
	return true
}

func pruneProjectCaches(toolCache string, now time.Time) {
	last := lastProjectCachePrune.Load()
	if now.UnixNano()-last < int64(24*time.Hour) || !lastProjectCachePrune.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	for _, kind := range []string{lintCacheKind, lspCacheKind} {
		base := filepath.Join(toolCache, kind)
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err == nil && entry.IsDir() && now.Sub(info.ModTime()) > projectCacheIdle {
				_ = os.RemoveAll(filepath.Join(base, entry.Name()))
			}
		}
	}
}
