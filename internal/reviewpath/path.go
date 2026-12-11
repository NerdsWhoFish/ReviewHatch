package reviewpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Excluded applies to both review-relative paths and their resolved roots.
func Excluded(name string) bool {
	for segment := range strings.SplitSeq(strings.ToLower(filepath.ToSlash(name)), "/") {
		switch segment {
		case ".git", ".hg", ".svn", "node_modules", ".venv", ".terraform", ".cache", ".ssh", ".aws", ".gnupg", ".npmrc", ".netrc", ".env":
			return true
		}
		if strings.HasPrefix(segment, ".env.") {
			return true
		}
	}
	return false
}

func HasMultipleLinks(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && stat.Nlink > 1
}

// ContainsDirectory uses filesystem identity for symlinks and case aliases.
func ContainsDirectory(directory, target string) (bool, error) {
	if relative, err := filepath.Rel(directory, target); err == nil && filepath.IsLocal(relative) {
		return true, nil
	}
	info, err := os.Stat(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	current := filepath.Clean(target)
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			current = resolved
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || current == filepath.Dir(current) {
			return false, err
		}
		current = filepath.Dir(current)
	}
	for ; ; current = filepath.Dir(current) {
		entry, err := os.Stat(current)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, entry) {
			return true, nil
		}
		if current == filepath.Dir(current) {
			return false, nil
		}
	}
}
