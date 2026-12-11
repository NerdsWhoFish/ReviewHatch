package reviewpath

import (
	"io/fs"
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
