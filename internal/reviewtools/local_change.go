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

	"github.com/NerdsWhoFish/ReviewHatch/internal/reviewpath"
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

// CollectLocalChange reads Git and the worktree without updating either.
func CollectLocalChange(parent context.Context, directory, base string) (LocalChange, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	root, err := openProject(directory, false)
	if err != nil {
		return LocalChange{}, errors.New("could not open the local review workspace")
	}
	defer func() { _ = root.Close() }()
	top, err := localGit(ctx, root.Name(), 4096, "rev-parse", "--show-toplevel")
	if err != nil {
		return LocalChange{}, errors.New("full-change review requires a Git worktree")
	}
	topPath, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil || topPath != root.Name() {
		return LocalChange{}, errors.New("full-change review requires the authorized Git worktree root")
	}
	base, baseCommit, err := resolveLocalBase(ctx, root.Name(), base)
	if err != nil {
		return LocalChange{}, err
	}
	headData, err := localGit(ctx, root.Name(), 256, "rev-parse", "--verify", "HEAD")
	headCommit := strings.TrimSpace(string(headData))
	if err != nil || !gitObjectID(headCommit) {
		return LocalChange{}, errors.New("could not resolve the current Git commit")
	}
	out, err := localGit(ctx, root.Name(), 256, "merge-base", baseCommit, headCommit)
	mergeBase := strings.TrimSpace(string(out))
	if err != nil || !gitObjectID(mergeBase) {
		return LocalChange{}, errors.New("could not find a common ancestor with the review base")
	}
	before, err := localTree(ctx, root.Name(), mergeBase)
	if err != nil {
		return LocalChange{}, err
	}
	head, err := localTree(ctx, root.Name(), headCommit)
	if err != nil {
		return LocalChange{}, err
	}
	tracked, err := localGit(ctx, root.Name(), 4<<20, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return LocalChange{}, errors.New("could not enumerate worktree paths within the review limit")
	}
	paths := make(map[string]bool, len(before)+len(head))
	for name := range before {
		paths[name] = true
	}
	for name := range head {
		paths[name] = true
	}
	for _, name := range nulFields(tracked) {
		paths[name] = true
	}
	if len(paths) > maxSourceFiles {
		return LocalChange{}, errors.New("worktree exceeds the local review path limit")
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	slices.Sort(names)
	change := LocalChange{Base: base, MergeBase: mergeBase, Notes: make(map[string]string), Committed: true}
	remaining := localChangeBudget
	scanBudget := int64(1 << 30)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return LocalChange{}, errors.New("worktree scan reached the local review time limit")
		}
		if !sourcePath(name) {
			return LocalChange{}, errors.New("local change contains an unsafe or excluded review path")
		}
		current, err := localWorktreeEntry(root, name, len(mergeBase), &scanBudget)
		if err != nil {
			return LocalChange{}, fmt.Errorf("inspect %q: %w", name, err)
		}
		if current != head[name] {
			change.Committed = false
		}
		if current == before[name] {
			continue
		}
		if len(change.Files) == 256 {
			return LocalChange{}, errors.New("local change exceeds the 256-file review limit")
		}
		file, note, err := collectLocalFile(ctx, root, name, before[name], current, remaining)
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
	finalHead, err := localGit(ctx, root.Name(), 256, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(string(finalHead)) != headCommit {
		return LocalChange{}, errors.New("current Git commit changed during local review capture")
	}
	if len(change.Files) == 0 {
		return LocalChange{}, errors.New("there are no local changes to review against this base")
	}
	return change, nil
}

func resolveLocalBase(ctx context.Context, root, base string) (string, string, error) {
	candidates := []string{base}
	if base == "" {
		candidates = []string{"origin/HEAD", "origin/main", "main"}
	}
	for _, candidate := range candidates {
		if len(candidate) > 255 || strings.HasPrefix(candidate, "-") || strings.ContainsAny(candidate, "\x00\r\n") {
			break
		}
		data, err := localGit(ctx, root, 256, "rev-parse", "--verify", "--end-of-options", candidate+"^{commit}")
		commit := strings.TrimSpace(string(data))
		if err == nil && gitObjectID(commit) {
			return candidate, commit, nil
		}
	}
	return "", "", errors.New("could not resolve the local review base. Set --base to a local ref or commit")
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
	if info.IsDir() {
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
	if reviewpath.HasMultipleLinks(info) {
		return trackedChange{}, errLinkedSource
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
	var old, current []byte
	var note string
	switch entry.mode {
	case "":
	case "100644", "100755":
		if !gitObjectID(entry.object) {
			return file, "", errors.New("local change contains an invalid Git blob identifier")
		}
		body, err := localGit(ctx, root.Name(), maxSourceFile, "cat-file", "blob", entry.object)
		if err != nil {
			return file, "", fmt.Errorf("could not read the base version of %q within the review limit", name)
		}
		old = body
	default:
		return file, "", fmt.Errorf("local change has a symbolic link, submodule, or unsupported entry at %q", name)
	}
	if err := noSymlinks(root, name); err != nil && !errors.Is(err, syscall.ENOTDIR) {
		return file, "", fmt.Errorf("could not safely inspect %q", name)
	}
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
	case err == nil && info.IsDir():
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
		current, err = readRegular(root, name, true)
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

func localGit(ctx context.Context, root string, limit int, args ...string) ([]byte, error) {
	options := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.autorefreshindex=false"}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1"}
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
