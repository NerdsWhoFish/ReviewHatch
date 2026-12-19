package reviewpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const HeldEditRecoveryPrefix = ".reviewhatch-apply-"

func HeldEditRecovery(name string) bool {
	for segment := range segments(name) {
		if strings.HasPrefix(segment, HeldEditRecoveryPrefix) {
			return true
		}
	}
	return false
}

// PortableKey treats case and Unicode aliases as the same path on APFS.
func PortableKey(path string) string {
	return cases.Fold().String(norm.NFC.String(path))
}

// Excluded applies to both review-relative paths and their resolved roots.
func Excluded(name string) bool {
	for segment := range segments(name) {
		switch segment {
		case ".hg", ".svn", "node_modules", ".venv", ".terraform", ".cache":
			return true
		}
		if sensitiveSegment(segment) {
			return true
		}
	}
	return false
}

// Sensitive reports paths that hold repository internals or credentials. Unlike
// Excluded, it allows dependency and cache directories that tool runtimes use.
func Sensitive(name string) bool {
	for segment := range segments(name) {
		if sensitiveSegment(segment) {
			return true
		}
	}
	return false
}

func segments(name string) func(func(string) bool) {
	return strings.SplitSeq(strings.ToLower(filepath.ToSlash(name)), "/")
}

func sensitiveSegment(segment string) bool {
	switch segment {
	case ".git", ".ssh", ".aws", ".gnupg", ".npmrc", ".netrc", ".env":
		return true
	}
	return strings.HasPrefix(segment, ".env.") || strings.HasPrefix(segment, HeldEditRecoveryPrefix)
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
