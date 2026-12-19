package reviewtools

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const localChangeBudget = 8 << 20
const binaryLocalChangeNote = "Binary content is shown by byte count and SHA-256."

type LocalChange struct {
	Base      string
	MergeBase string
	Files     []File
	Notes     map[string]string
	Committed bool
}

type trackedChange struct {
	mode, object string
}

const gitlinkMode = "160000"

func regularMode(mode string) bool {
	return mode == "100644" || mode == "100755"
}

// Git neither tracks nor publishes sockets, pipes, or devices, so a worktree
// entry of that kind compares as absent.
func untrackable(info fs.FileInfo) bool {
	return info.Mode()&(fs.ModeSocket|fs.ModeNamedPipe|fs.ModeDevice|fs.ModeCharDevice|fs.ModeIrregular) != 0
}

// CollectLocalChange reads Git and the worktree without updating either.
func CollectLocalChange(parent context.Context, directory, base string) (LocalChange, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	root, err := openProject(directory, false)
	if err != nil {
		return LocalChange{}, errors.New("could not open the local review workspace")
	}
	defer func() { _ = root.Close() }()
	git := newHardenedGit(ctx, root.Name())
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.local_change.global_excludes", git.excludes != ""))
	if err := requireWorktreeRoot(ctx, git); err != nil {
		return LocalChange{}, err
	}
	commits, err := resolveLocalCommits(ctx, git, base)
	if err != nil {
		return LocalChange{}, err
	}
	scan, err := newLocalScan(ctx, git, root, commits)
	if err != nil {
		return LocalChange{}, err
	}
	change, err := scan.collect(ctx)
	if err != nil {
		return LocalChange{}, err
	}
	finalHead, err := git.output(ctx, 256, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(string(finalHead)) != commits.head {
		return LocalChange{}, errors.New("current Git commit changed during local review capture")
	}
	if len(change.Files) == 0 {
		return LocalChange{}, errors.New("there are no local changes to review against this base")
	}
	return change, nil
}

func requireWorktreeRoot(ctx context.Context, git hardenedGit) error {
	top, err := git.output(ctx, 4096, "rev-parse", "--show-toplevel")
	if err != nil {
		return errors.New("full-change review requires a Git worktree")
	}
	topPath, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil || topPath != git.root {
		return errors.New("full-change review requires the authorized Git worktree root")
	}
	return nil
}

type localCommits struct {
	base, head, mergeBase string
}

func resolveLocalCommits(ctx context.Context, git hardenedGit, base string) (localCommits, error) {
	base, baseCommit, err := resolveLocalBase(ctx, git, base)
	if err != nil {
		return localCommits{}, err
	}
	headData, err := git.output(ctx, 256, "rev-parse", "--verify", "HEAD")
	head := strings.TrimSpace(string(headData))
	if err != nil || !gitObjectID(head) {
		return localCommits{}, errors.New("could not resolve the current Git commit")
	}
	out, err := git.output(ctx, 256, "merge-base", baseCommit, head)
	mergeBase := strings.TrimSpace(string(out))
	if err != nil || !gitObjectID(mergeBase) {
		return localCommits{}, errors.New("could not find a common ancestor with the review base")
	}
	return localCommits{base: base, head: head, mergeBase: mergeBase}, nil
}

func resolveLocalBase(ctx context.Context, git hardenedGit, base string) (string, string, error) {
	candidates := []string{base}
	if base == "" {
		candidates = []string{"origin/HEAD", "origin/main", "main"}
	}
	for _, candidate := range candidates {
		if len(candidate) > 255 || strings.HasPrefix(candidate, "-") || strings.ContainsAny(candidate, "\x00\r\n") {
			break
		}
		data, err := git.output(ctx, 256, "rev-parse", "--verify", "--end-of-options", candidate+"^{commit}")
		commit := strings.TrimSpace(string(data))
		if err == nil && gitObjectID(commit) {
			return candidate, commit, nil
		}
	}
	return "", "", errors.New("could not resolve the local review base. Set --base to a local ref or commit")
}

// localScan compares every path Git knows about with the merge base and HEAD.
type localScan struct {
	git          hardenedGit
	root         *os.Root
	commits      localCommits
	before, head map[string]trackedChange
	names        []string
}

func newLocalScan(ctx context.Context, git hardenedGit, root *os.Root, commits localCommits) (*localScan, error) {
	before, err := localTree(ctx, git.root, commits.mergeBase)
	if err != nil {
		return nil, err
	}
	head, err := localTree(ctx, git.root, commits.head)
	if err != nil {
		return nil, err
	}
	listed, err := git.output(ctx, 4<<20, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, errors.New("could not enumerate worktree paths within the review limit")
	}
	paths := make(map[string]bool, len(before)+len(head))
	for name := range before {
		paths[name] = true
	}
	for name := range head {
		paths[name] = true
	}
	for _, name := range nulFields(listed) {
		paths[name] = true
	}
	if len(paths) > maxSourceFiles {
		return nil, errors.New("worktree exceeds the local review path limit")
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	slices.Sort(names)
	return &localScan{git: git, root: root, commits: commits, before: before, head: head, names: names}, nil
}

// Excluded paths may be hashed for comparison but fail only when changed.
func (s *localScan) collect(ctx context.Context) (LocalChange, error) {
	change := LocalChange{Base: s.commits.base, MergeBase: s.commits.mergeBase, Notes: make(map[string]string), Committed: true}
	remaining := localChangeBudget
	scanBudget := int64(1 << 30)
	for _, name := range s.names {
		if err := ctx.Err(); err != nil {
			return LocalChange{}, errors.New("worktree scan reached the local review time limit")
		}
		if reviewpath.HeldEditRecovery(name) {
			return LocalChange{}, errors.New("ReviewRabbit edit queue recovery artifacts need attention before a full-change review")
		}
		if !relativePath(name) {
			return LocalChange{}, errors.New("local change contains an unsafe or excluded review path")
		}
		current, err := s.worktreeEntry(ctx, name, &scanBudget)
		if err != nil {
			return LocalChange{}, fmt.Errorf("inspect %q: %w", name, err)
		}
		if current != s.head[name] {
			change.Committed = false
		}
		if current == s.before[name] {
			continue
		}
		if !sourcePath(name) {
			return LocalChange{}, errors.New("local change contains an unsafe or excluded review path")
		}
		if len(change.Files) == 256 {
			return LocalChange{}, errors.New("local change exceeds the 256-file review limit")
		}
		file, note, err := collectLocalFile(ctx, s.root, name, s.before[name], current, remaining)
		if err != nil {
			return LocalChange{}, err
		}
		if file.Before == nil && file.After == nil {
			continue
		}
		if file.Before != nil && file.After != nil && *file.Before == *file.After && note == "" {
			continue
		}
		for _, side := range []*string{file.Before, file.After} {
			if side != nil {
				remaining -= len(*side)
			}
		}
		if remaining < 0 {
			return LocalChange{}, errors.New("local change exceeds the 8 MiB review limit")
		}
		change.Files = append(change.Files, file)
		if note != "" {
			change.Notes[name] = note
		}
	}
	return change, nil
}

func (s *localScan) worktreeEntry(ctx context.Context, name string, budget *int64) (trackedChange, error) {
	for _, recorded := range []trackedChange{s.head[name], s.before[name]} {
		if recorded.mode == gitlinkMode {
			return s.submoduleEntry(ctx, name, recorded, budget)
		}
	}
	return localWorktreeEntry(s.root, name, len(s.commits.mergeBase), budget)
}

// Git compares a checked-out submodule by its HEAD commit and reports an
// uninitialized one as unmodified.
func (s *localScan) submoduleEntry(ctx context.Context, name string, recorded trackedChange, budget *int64) (trackedChange, error) {
	if err := noSymlinks(s.root, name); err != nil && !errors.Is(err, syscall.ENOTDIR) {
		return trackedChange{}, err
	}
	info, err := s.root.Lstat(name)
	if err != nil || !info.IsDir() {
		return localWorktreeEntry(s.root, name, len(s.commits.mergeBase), budget)
	}
	if _, err := s.root.Lstat(path.Join(name, ".git")); errors.Is(err, fs.ErrNotExist) {
		return recorded, nil
	} else if err != nil {
		return trackedChange{}, err
	}
	out, err := s.git.in(filepath.Join(s.root.Name(), filepath.FromSlash(name))).output(ctx, 256, "rev-parse", "--verify", "HEAD")
	commit := strings.TrimSpace(string(out))
	if err != nil || !gitObjectID(commit) {
		return trackedChange{}, errors.New("could not resolve the checked-out submodule commit")
	}
	return trackedChange{mode: gitlinkMode, object: commit}, nil
}

func localTree(ctx context.Context, root, ref string) (map[string]trackedChange, error) {
	raw, err := localGit(ctx, root, 8<<20, "ls-tree", "-rz", "--full-tree", ref)
	if err != nil {
		return nil, errors.New("could not read the Git tree within the review limit")
	}
	paths := make(map[string]trackedChange)
	for _, record := range nulFields(raw) {
		header, name, found := strings.Cut(record, "\t")
		fields := strings.Fields(header)
		if !found || len(fields) != 3 || !gitObjectID(fields[2]) {
			return nil, errors.New("invalid tree entry returned by Git")
		}
		paths[name] = trackedChange{mode: fields[0], object: fields[2]}
	}
	return paths, nil
}

// Hashing exposes no content, so hard-linked files are refused only when changed.
func localWorktreeEntry(root *os.Root, name string, objectLength int, budget *int64) (trackedChange, error) {
	if err := noSymlinks(root, path.Dir(name)); errors.Is(err, syscall.ENOTDIR) {
		return trackedChange{}, nil
	} else if err != nil {
		return trackedChange{}, err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return trackedChange{}, nil
	}
	if err != nil {
		return trackedChange{}, err
	}
	if info.IsDir() || untrackable(info) {
		return trackedChange{}, nil
	}
	size := info.Size()
	if size > *budget {
		return trackedChange{}, errors.New("worktree exceeds the local review scan budget")
	}
	*budget -= size
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		if err != nil {
			return trackedChange{}, err
		}
		object := gitBlobHasher(int64(len(target)), objectLength)
		_, _ = io.WriteString(object, target)
		return trackedChange{mode: "120000", object: hex.EncodeToString(object.Sum(nil))}, nil
	}
	if !info.Mode().IsRegular() {
		return trackedChange{}, errors.New("worktree contains an unsupported entry")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return trackedChange{}, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Size() != size {
		return trackedChange{}, errors.New("worktree changed during the scan")
	}
	object := gitBlobHasher(size, objectLength)
	count, err := io.Copy(object, io.LimitReader(file, size+1))
	if err != nil || count != size {
		return trackedChange{}, errors.New("worktree changed during the scan")
	}
	mode := "100644"
	if info.Mode().Perm()&0100 != 0 {
		mode = "100755"
	}
	return trackedChange{mode: mode, object: hex.EncodeToString(object.Sum(nil))}, nil
}

func gitBlobHasher(size int64, objectLength int) hash.Hash {
	object := sha256.New()
	if objectLength == 40 {
		object = sha1.New()
	}
	_, _ = fmt.Fprintf(object, "blob %d\x00", size)
	return object
}

func nulFields(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

func collectLocalFile(ctx context.Context, root *os.Root, name string, entry, expected trackedChange, remaining int) (File, string, error) {
	if !sourcePath(name) {
		return File{}, "", errors.New("local change contains an unsafe or excluded review path")
	}
	file := File{Path: name}
	for _, side := range []trackedChange{entry, expected} {
		if side.mode != "" && !regularMode(side.mode) {
			return file, "", fmt.Errorf("local change has a symbolic link, submodule, or unsupported entry at %q", name)
		}
	}
	var old, current []byte
	var note string
	if entry.mode != "" {
		if !gitObjectID(entry.object) {
			return file, "", errors.New("local change contains an invalid Git blob identifier")
		}
		body, err := localGit(ctx, root.Name(), maxSourceFile, "cat-file", "blob", entry.object)
		if err != nil {
			return file, "", fmt.Errorf("could not read the base version of %q within the review limit", name)
		}
		old = body
	}
	if err := noSymlinks(root, name); err != nil && !errors.Is(err, syscall.ENOTDIR) {
		return file, "", fmt.Errorf("could not safely inspect %q", name)
	}
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
	case err == nil && (info.IsDir() || untrackable(info)):
		info = nil
	case err != nil || !info.Mode().IsRegular():
		return file, "", fmt.Errorf("local change has a non-regular worktree entry at %q", name)
	default:
		if (info.Mode().Perm()&0100 != 0) != (entry.mode == "100755") {
			if info.Mode().Perm()&0100 != 0 {
				note = "Executable bit set."
			} else {
				note = "Executable bit cleared."
			}
		}
		current, err = readInspected(root, name, true, info)
		if errors.Is(err, errLinkedSource) {
			return file, "", fmt.Errorf("local change has a hard-linked file at %q", name)
		}
		if err != nil {
			return file, "", fmt.Errorf("could not read %q within the local review limit", name)
		}
	}
	if (info == nil) != (expected.mode == "") {
		return file, "", errors.New("worktree changed during local review capture")
	}
	if info != nil {
		object := gitBlobHasher(int64(len(current)), len(expected.object))
		_, _ = object.Write(current)
		executable := info.Mode().Perm()&0100 != 0
		if hex.EncodeToString(object.Sum(nil)) != expected.object || executable != (expected.mode == "100755") {
			return file, "", errors.New("worktree changed during local review capture")
		}
	}
	binary := !utf8.Valid(old) || !utf8.Valid(current) || bytes.IndexByte(old, 0) >= 0 || bytes.IndexByte(current, 0) >= 0
	if binary {
		note = strings.TrimSpace(note + " " + binaryLocalChangeNote)
	} else if len(old)+len(current) > remaining {
		return file, "", errors.New("local change exceeds the 8 MiB review limit")
	}
	if entry.mode != "" {
		file.Before = new(localReviewText(old, binary))
	}
	if info != nil {
		file.After = new(localReviewText(current, binary))
	}
	return file, note, nil
}

func IsBinaryLocalChange(note string) bool {
	return strings.HasSuffix(note, binaryLocalChangeNote)
}

func localReviewText(data []byte, binary bool) string {
	if binary {
		return fmt.Sprintf("Bytes: %d\nSHA-256: %x\n", len(data), sha256.Sum256(data))
	}
	return string(data)
}

func gitObjectID(value string) bool {
	return (len(value) == 40 || len(value) == 64) && strings.IndexFunc(value, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	}) == -1
}

// localGit runs object and tree reads, which do not consult ignore rules.
func localGit(ctx context.Context, root string, limit int, args ...string) ([]byte, error) {
	return hardenedGit{root: root}.output(ctx, limit, args...)
}

// hardenedGit reads a repository with only its own configuration. System and
// global settings cannot add hooks, filters, replace refs, fsmonitor daemons,
// or lazy fetches to a review read.
type hardenedGit struct {
	root     string
	excludes string
}

// The operator's global excludes still apply, so enumerated paths match their
// git status. An ignored file reaches publication only after it is added, and
// then it is tracked and reviewed.
func newHardenedGit(ctx context.Context, root string) hardenedGit {
	return hardenedGit{root: root, excludes: operatorExcludesFile(ctx)}
}

func (g hardenedGit) in(directory string) hardenedGit {
	return hardenedGit{root: directory, excludes: g.excludes}
}

func (g hardenedGit) command(ctx context.Context, args ...string) *exec.Cmd {
	options := []string{"--no-optional-locks", "--literal-pathspecs",
		"-c", "core.fsmonitor=false", "-c", "diff.autorefreshindex=false"}
	if g.excludes != "" {
		options = append(options, "-c", "core.excludesFile="+g.excludes)
	}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Dir = g.root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
	}
	return cmd
}

func (g hardenedGit) output(ctx context.Context, limit int, args ...string) ([]byte, error) {
	return boundedOutput(g.command(ctx, args...), limit)
}

func boundedOutput(cmd *exec.Cmd, limit int) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(pipe, int64(limit)+1))
	if err != nil || len(out) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("output from Git exceeds the local review limit")
	}
	return out, cmd.Wait()
}

// operatorExcludesFile reads one key with the operator's own environment.
// Reading configuration runs no hooks or filters.
func operatorExcludesFile(ctx context.Context) string {
	cmd := exec.CommandContext(ctx, "git", "config", "--global", "--includes", "--path", "--get", "core.excludesFile")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	if out, err := boundedOutput(cmd, 4096); err == nil {
		if configured := strings.TrimSuffix(string(out), "\n"); filepath.IsAbs(configured) {
			return configured
		}
		return ""
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "git", "ignore")
	}
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".config", "git", "ignore")
	}
	return ""
}
