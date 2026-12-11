// Package prsource imports read-only GitHub pull request snapshots.
package prsource

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type Ref struct {
	Owner, Repo string
	Number      int
}

type Revision struct {
	Ref                               Ref
	RepositoryID                      int64
	Private                           bool
	URL, Title, Base, MergeBase, Head string
	Files                             []File
	headRepo                          repository
}

type File struct {
	Path, PreviousPath, Identity, Limitation string
	Before, After                            *string
}

type Note struct {
	ID, ThreadID, Author, URL, Body, Path, Side string
	Line, EndLine                               int
	Outdated                                    bool
}

var (
	ErrInvalidURL   = errors.New("use a GitHub.com pull request URL")
	ErrUnauthorized = errors.New("GitHub pull request is unavailable or the repository is not authorized")
	ErrPrivate      = errors.New("private GitHub repository is not authorized")
	ErrChanged      = errors.New("GitHub pull request changed while it was loading; retry the import")
	errIncomplete   = errors.New("GitHub returned incomplete pull request data")
	errTooLarge     = errors.New("GitHub response exceeds the supported size limit")
	ownerPattern    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	shaPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func Parse(raw string) (Ref, error) {
	var ref Ref
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") ||
		u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ref, ErrInvalidURL
	}
	parts := strings.Split(strings.TrimSuffix(u.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "" || parts[3] != "pull" || !validRepository(parts[1], parts[2]) {
		return ref, ErrInvalidURL
	}
	number, err := strconv.Atoi(parts[4])
	if err != nil || number < 1 || strconv.Itoa(number) != parts[4] {
		return ref, ErrInvalidURL
	}
	return Ref{Owner: strings.ToLower(parts[1]), Repo: strings.ToLower(parts[2]), Number: number}, nil
}

func validRepository(owner, repo string) bool {
	return ownerPattern.MatchString(owner) && repoPattern.MatchString(repo) && repo != "." && repo != ".."
}

func validPath(path string) bool {
	return len(path) <= 4096 && path != "." && fs.ValidPath(path) &&
		!strings.ContainsRune(path, '\\') && strings.IndexFunc(path, unicode.IsControl) < 0
}

func (r Ref) repoPath() string { return "/repos/" + r.Owner + "/" + r.Repo }

func (r Ref) pullPath() string { return fmt.Sprintf("%s/pulls/%d", r.repoPath(), r.Number) }

func (r Ref) link() string {
	return fmt.Sprintf("https://github.com/%s/%s/pull/%d", r.Owner, r.Repo, r.Number)
}
