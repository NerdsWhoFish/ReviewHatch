package reviewtools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type snapshotInputs struct {
	ctx         context.Context
	explicit    map[string]bool
	discover    bool
	directories []string
	required    func(string) bool
	optional    func(string) bool
	navigation  bool
	incomplete  bool
	check       string
	// afterOnly leaves the before tree empty; lint reads only the proposal.
	afterOnly bool
}

type inputLimitError struct {
	file  string
	limit string
	check string
}

func (e *inputLimitError) Error() string {
	return fmt.Sprintf("Check %s needs %q, which exceeds the %s snapshot limit.", e.check, e.file, e.limit)
}

func (e *inputLimitError) CheckMessage() string {
	return e.Error()
}

const incompleteNavigation = "navigation-incomplete"

func (s *Snapshot) NavigationLimited() bool {
	_, err := os.Stat(filepath.Join(s.directory, incompleteNavigation))
	return err == nil
}

func CaptureForReview(ctx context.Context, directory string, revision Revision, servers []LSPProfile) (*Snapshot, error) {
	navigate := !revision.FilesOnly && slices.ContainsFunc(revision.Files, func(file File) bool {
		return HasLanguageServer(servers, file.Path)
	})
	if !navigate {
		revision.FilesOnly = true
		return CaptureAt(directory, revision)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	snapshot, err := captureAt(directory, revision, workspaceInputs(bounded))
	if err == nil || ctx.Err() != nil {
		return snapshot, err
	}
	revision.FilesOnly = true
	return captureAt(directory, revision, &snapshotInputs{ctx: ctx, navigation: true, incomplete: true})
}

func copyInputs(stage string, root *os.Root, before, after string, changes map[string]File, inputs *snapshotInputs) (int, error) {
	names, overflow, err := inputNames(root, changes, inputs)
	if err != nil && !inputs.navigation {
		return 0, err
	}
	incomplete := overflow || inputs.incomplete || err != nil
	omitted := make(map[InputOmission]bool)
	if overflow {
		omitted[OmittedOversized] = true
	}
	budget := maxSourceBytes
	for _, change := range changes {
		for _, source := range []*string{change.Before, change.After} {
			if source != nil {
				budget -= len(*source)
			}
		}
	}
	var mu sync.Mutex
	count, size := len(changes), 0
	copyInput := func(name string) error {
		required := inputs.isRequired(name)
		mu.Lock()
		files, remaining := count, budget-size
		mu.Unlock()
		data, omission, err := readSnapshotInput(root, name, required, inputs.explicit[name], files, remaining, inputs.check)
		if err != nil {
			return err
		}
		mu.Lock()
		// Other copies may have used the budget since this read began.
		if omission == "" && (count >= maxSourceFiles || size+len(data) > budget) {
			if required {
				mu.Unlock()
				return &inputLimitError{file: name, limit: "project size or file-count", check: inputs.check}
			}
			omission = OmittedOversized
		}
		if omission != "" {
			incomplete = true
			if omission != inputAbsent {
				omitted[omission] = true
			}
			mu.Unlock()
			return nil
		}
		count++
		size += len(data)
		mu.Unlock()
		if inputs.afterOnly {
			return writeSource(after, name, data)
		}
		return copyUnchanged(before, after, name, data)
	}
	// Required inputs claim the budget before optional ones.
	boundary := len(names)
	for index, name := range names {
		if !inputs.isRequired(name) {
			boundary = index
			break
		}
	}
	for _, phase := range [][]string{names[:boundary], names[boundary:]} {
		stopped, err := copyConcurrently(inputs.ctx, phase, copyInput)
		if err != nil {
			return 0, err
		}
		if stopped != nil {
			if !inputs.navigation {
				return 0, stopped
			}
			incomplete = true
			break
		}
	}
	if inputs.navigation && incomplete {
		if err := os.WriteFile(filepath.Join(stage, incompleteNavigation), nil, 0600); err != nil {
			return 0, err
		}
	}
	return size, recordOmissions(inputs.ctx, stage, omitted)
}

// Each file costs several syscalls, so a large project needs concurrent copies
// to fit the navigation capture deadline.
const snapshotCopyWorkers = 8

// copyConcurrently returns the context error that stopped dispatch early, or
// the first copy failure.
func copyConcurrently(ctx context.Context, names []string, copyInput func(string) error) (stopped, failure error) {
	var mu sync.Mutex
	work := make(chan string)
	var workers sync.WaitGroup
	for range snapshotCopyWorkers {
		workers.Go(func() {
			for name := range work {
				if err := copyInput(name); err != nil {
					mu.Lock()
					if failure == nil {
						failure = err
					}
					mu.Unlock()
				}
			}
		})
	}
	for _, name := range names {
		if stopped = ctx.Err(); stopped != nil {
			break
		}
		mu.Lock()
		failed := failure != nil
		mu.Unlock()
		if failed {
			break
		}
		work <- name
	}
	close(work)
	workers.Wait()
	return stopped, failure
}

func recordOmissions(ctx context.Context, stage string, omitted map[InputOmission]bool) error {
	reasons := slices.Sorted(maps.Keys(omitted))
	values := make([]string, 0, len(reasons))
	var record []byte
	for _, reason := range reasons {
		values = append(values, string(reason))
		record = fmt.Appendln(record, reason)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.StringSlice("reviewhatch.snapshot.omitted_inputs", values))
	if len(reasons) == 0 {
		return nil
	}
	return os.WriteFile(filepath.Join(stage, omittedInputsFile), record, 0600)
}

// copyUnchanged stores one inode for both trees. Later writes replace entries.
func copyUnchanged(before, after, name string, data []byte) error {
	if err := writeSource(before, name, data); err != nil {
		return err
	}
	dst := filepath.Join(after, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	return os.Link(filepath.Join(before, filepath.FromSlash(name)), dst)
}

func (inputs *snapshotInputs) isRequired(name string) bool {
	return inputs.explicit[name] || inputs.required != nil && inputs.required(name)
}

// A tracked file deleted in the worktree has nothing to copy and is not omitted.
const inputAbsent InputOmission = "absent"

// readSnapshotInput fails for a required input and reports why another is left out.
func readSnapshotInput(root *os.Root, name string, required, explicit bool, count, remaining int, check string) ([]byte, InputOmission, error) {
	parent, leaf, closeParent, err := openInputParent(root, name)
	var info fs.FileInfo
	if err == nil {
		defer closeParent()
		info, err = parent.Lstat(leaf)
	}
	if err != nil || !info.Mode().IsRegular() {
		if required && (explicit || !errors.Is(err, fs.ErrNotExist)) {
			return nil, "", fmt.Errorf("required snapshot input %q is unavailable", name)
		}
		return nil, unavailableInput(info, err), nil
	}
	var limit string
	switch {
	case info.Size() > maxSourceFile:
		limit = "8 MiB per-file"
	case count >= maxSourceFiles || info.Size() > int64(remaining):
		limit = "project size or file-count"
	}
	if limit != "" {
		if required {
			return nil, "", &inputLimitError{file: name, limit: limit, check: check}
		}
		return nil, OmittedOversized, nil
	}
	data, err := readInputFile(parent, leaf, true, info)
	if err != nil {
		if required {
			return nil, "", fmt.Errorf("read required snapshot input %q: %w", name, err)
		}
		if errors.Is(err, errLinkedSource) {
			return nil, OmittedLinked, nil
		}
		return nil, OmittedUnreadable, nil
	}
	if len(data) > remaining {
		if required {
			return nil, "", &inputLimitError{file: name, limit: "project size", check: check}
		}
		return nil, OmittedOversized, nil
	}
	return data, "", nil
}

func unavailableInput(info fs.FileInfo, err error) InputOmission {
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir():
		return inputAbsent
	case errors.Is(err, errInputParent) || err == nil && info.Mode()&fs.ModeSymlink != 0:
		return OmittedLinked
	default:
		return OmittedUnreadable
	}
}

var errInputParent = errors.New("snapshot input parent is not a directory")

func inputInfo(root *os.Root, name string) (fs.FileInfo, error) {
	parent, leaf, closeParent, err := openInputParent(root, name)
	if err != nil {
		return nil, err
	}
	defer closeParent()
	return parent.Lstat(leaf)
}

func inputNames(root *os.Root, changes map[string]File, inputs *snapshotInputs) ([]string, bool, error) {
	seen := make(map[string]bool)
	var required, optional []string
	incomplete := false
	add := func(name string) error {
		if _, changed := changes[name]; changed || seen[name] || !sourcePath(name) {
			return nil
		}
		if inputs.isRequired(name) {
			if len(required) >= maxSourceFiles {
				return &inputLimitError{file: name, limit: "project file-count", check: inputs.check}
			}
			required = append(required, name)
		} else if inputs.optional != nil && inputs.optional(name) {
			if len(optional) >= maxSourceFiles {
				incomplete = true
				return nil
			}
			optional = append(optional, name)
		} else {
			return nil
		}
		seen[name] = true
		return nil
	}
	for name := range inputs.explicit {
		if err := add(name); err != nil {
			return nil, false, err
		}
	}
	var err error
	if inputs.discover {
		err = gitInputs(inputs.ctx, root, inputs.directories, changes, add)
		if errors.Is(err, errOutsideGit) {
			err = walkInputs(root, inputs, add)
		}
	}
	slices.Sort(required)
	slices.Sort(optional)
	return append(required, optional...), incomplete, err
}

func walkInputs(root *os.Root, inputs *snapshotInputs, add func(string) error) error {
	directories := inputs.directories
	if len(directories) == 0 {
		directories = []string{"."}
	}
	for _, dir := range directories {
		err := fs.WalkDir(root.FS(), dir, func(name string, entry fs.DirEntry, entryErr error) error {
			if entryErr != nil {
				return entryErr
			}
			if err := inputs.ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() {
				if name != "." && !sourcePath(name) {
					return fs.SkipDir
				}
				return nil
			}
			return add(name)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

var errOutsideGit = errors.New("snapshot root is outside Git")

func gitInputs(parent context.Context, root *os.Root, directories []string, changes map[string]File, add func(string) error) error {
	for current := root.Name(); ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if current == filepath.Dir(current) {
			return errOutsideGit
		}
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if len(directories) == 0 {
		directories = []string{"."}
	}
	groups, err := gitInputGroups(root, directories, changes)
	if err != nil {
		return err
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.snapshot.nested_worktree", len(groups) > 1 || groups["."] == nil))
	git := newHardenedGit(ctx, root.Name())
	for _, dir := range slices.Sorted(maps.Keys(groups)) {
		prefix := ""
		if dir != "." {
			prefix = dir + "/"
		}
		err := listGitInputs(ctx, git.in(filepath.Join(root.Name(), dir)), groups[dir], func(name string) error {
			if _, gitlink := groups[prefix+name]; gitlink {
				return nil
			}
			return add(prefix + name)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// The parent index lists a submodule as one gitlink. Only enter nested
// worktrees on changed paths, and keep each pathspec relative to its index.
func gitInputGroups(root *os.Root, directories []string, changes map[string]File) (map[string][]string, error) {
	worktrees := map[string]bool{".": true}
	for name := range changes {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, visited := worktrees[dir]; visited {
				break
			}
			info, err := root.Lstat(path.Join(dir, ".git"))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			worktrees[dir] = err == nil && (info.IsDir() || info.Mode().IsRegular())
		}
	}
	groups := make(map[string][]string)
	for _, dir := range directories {
		base := dir
		for !worktrees[base] {
			base = path.Dir(base)
		}
		relative := "."
		if base != dir {
			relative, _ = withinLintProject(dir, base)
		}
		groups[base] = append(groups[base], relative)
	}
	// A profile without a local marker can select a project above a gitlink.
	for dir, isWorktree := range worktrees {
		if !isWorktree || dir == "." {
			continue
		}
		for _, scope := range directories {
			if _, inside := withinLintProject(dir, scope); inside {
				groups[dir] = []string{"."}
				break
			}
		}
	}
	return groups, nil
}

func listGitInputs(parent context.Context, git hardenedGit, directories []string, add func(string) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	args := []string{"ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z", "--"}
	cmd := git.command(ctx, append(args, directories...)...)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(output)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if end := bytes.IndexByte(data, 0); end >= 0 {
			return end + 1, data[:end], nil
		}
		if atEOF && len(data) != 0 {
			return 0, nil, errors.New("incomplete Git snapshot path")
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		if err := add(scanner.Text()); err != nil {
			cancel()
			_ = cmd.Wait()
			return err
		}
	}
	if scanner.Err() != nil {
		cancel()
	}
	if err := cmd.Wait(); err != nil || scanner.Err() != nil {
		return errors.New("could not enumerate bounded Git snapshot inputs")
	}
	return nil
}
