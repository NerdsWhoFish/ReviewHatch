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

// A project cache nobody has linted for this long is dropped. The tool trims
// its own unused entries after five days.
const lintCacheIdle = 14 * 24 * time.Hour

// Go refreshes an entry's mtime at most hourly, hence the extra hour.
const goCacheUnused = 5*24*time.Hour + time.Hour

var lastLintCachePrune atomic.Int64

// lintCacheFor returns the persistent cache directory a profile may write for
// this revision, or "" when the run keeps a private cache. See ADR 0011.
func lintCacheFor(project Revision, profile LintProfile, now time.Time) (string, error) {
	if project.ToolCache == "" || !sharedLintCacheAllowed(project, profile) {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(project.Root)
	if err != nil {
		return "", err
	}
	identity, err := json.Marshal([]any{root, profile.Name, profile.Command, profile.RuntimePaths})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(identity)
	base := filepath.Join(project.ToolCache, "lint")
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	directory := filepath.Join(base, hex.EncodeToString(digest[:16]))
	if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return "", errors.New("lint cache is not a directory")
	}
	if err := os.Chtimes(directory, now, now); err != nil {
		return "", err
	}
	pruneLintCaches(base, now)
	trimGoBuildCache(filepath.Join(directory, "go-build"), now)
	return directory, nil
}

// cmd/go skips its own trim for go list, the only Go command lint tools run,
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

func pruneLintCaches(base string, now time.Time) {
	last := lastLintCachePrune.Load()
	if now.UnixNano()-last < int64(24*time.Hour) || !lastLintCachePrune.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && entry.IsDir() && now.Sub(info.ModTime()) > lintCacheIdle {
			_ = os.RemoveAll(filepath.Join(base, entry.Name()))
		}
	}
}
