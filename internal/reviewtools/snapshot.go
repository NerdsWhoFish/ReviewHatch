package reviewtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
)

const (
	maxSourceFile  = 8 << 20
	maxSourceBytes = 256 << 20
	maxSourceFiles = 32000
)

type File struct {
	Path   string  `json:"path"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type Revision struct {
	Root      string `json:"root"`
	Files     []File `json:"files"`
	FilesOnly bool   `json:"filesOnly,omitempty"`
	LiveLint  bool   `json:"-"`
	// ToolCache holds persistent per-project lint caches; empty keeps them private.
	ToolCache string `json:"-"`
}

// Snapshot references immutable before and after trees on the agent host.
type Snapshot struct {
	directory string
	temporary bool
	lintCache string
}

// Capture freezes an approved project for lint and navigation.
func Capture(revision Revision) (*Snapshot, error) {
	return capture(revision, nil)
}

func capture(revision Revision, inputs *snapshotInputs) (*Snapshot, error) {
	base, err := os.MkdirTemp("", "reviewhatch-source-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary review workspace: %w", err)
	}
	directory := filepath.Join(base, "source")
	snapshot, err := captureAt(directory, revision, inputs)
	if err != nil {
		_ = os.RemoveAll(base)
		return nil, err
	}
	snapshot.temporary = true
	return snapshot, nil
}

// CaptureAt publishes an immutable snapshot atomically at a new private path.
// Only the broker may select the destination and authorize the source root.
func CaptureAt(directory string, revision Revision) (*Snapshot, error) {
	return captureAt(directory, revision, nil)
}

func captureAt(directory string, revision Revision, inputs *snapshotInputs) (*Snapshot, error) {
	root, err := openProject(revision.Root, revision.FilesOnly)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	files, err := proposedFiles(revision.Files, revision.LiveLint)
	if err != nil {
		return nil, err
	}
	if err := checkBaseline(root, files); err != nil {
		return nil, err
	}
	project := ""
	if !revision.FilesOnly {
		project = root.Name()
	}
	return publishSnapshot(directory, project, files, func(stage string) error {
		if err := populate(stage, root, files, revision.FilesOnly, inputs); err != nil {
			return err
		}
		return checkBaseline(root, files)
	})
}

func publishSnapshot(directory, project string, files map[string]File, build func(string) error) (*Snapshot, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(directory))
	if err != nil || !filepath.IsAbs(parent) || (project != "" && beneath(project, parent)) {
		return nil, errors.New("snapshot storage must exist outside the project")
	}
	final := filepath.Join(parent, filepath.Base(directory))
	if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("snapshot destination already exists or cannot be inspected")
	}
	stage, err := os.MkdirTemp(parent, ".snapshot-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := build(stage); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	manifest, err := json.Marshal(paths)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "changes.json"), manifest, 0600); err != nil {
		return nil, err
	}
	if err := os.Rename(stage, final); err != nil {
		return nil, fmt.Errorf("publish snapshot: %w", err)
	}
	return OpenSnapshot(final)
}

func OpenSnapshot(directory string) (*Snapshot, error) {
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil || !filepath.IsAbs(resolved) {
		return nil, errors.New("snapshot directory is unavailable")
	}
	for _, side := range []string{"before", "after"} {
		if info, err := os.Lstat(filepath.Join(resolved, side)); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("snapshot %s tree is unavailable", side)
		}
	}
	return &Snapshot{directory: resolved}, nil
}

func (s *Snapshot) Close() error {
	if s.temporary {
		return os.RemoveAll(filepath.Dir(s.directory))
	}
	return nil
}

func (s *Snapshot) ReadFile(side, name string) ([]byte, error) {
	if !sourcePath(name) {
		return nil, errors.New("invalid snapshot file path")
	}
	tree, err := s.tree(side)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(tree)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readRegular(root, name, false)
}

func (s *Snapshot) tree(side string) (string, error) {
	switch side {
	case "before", "old":
		return filepath.Join(s.directory, "before"), nil
	case "after", "new":
		return filepath.Join(s.directory, "after"), nil
	default:
		return "", errors.New("review side must be before or after")
	}
}

func (s *Snapshot) changedPaths() ([]string, error) {
	data, err := os.ReadFile(filepath.Join(s.directory, "changes.json"))
	if err != nil {
		return nil, err
	}
	var paths []string
	if err := json.Unmarshal(data, &paths); err != nil {
		return nil, err
	}
	for _, name := range paths {
		if !sourcePath(name) {
			return nil, errors.New("snapshot manifest contains an invalid path")
		}
	}
	return paths, nil
}

// CheckBaseline tests the preimage of each proposed file without touching it.
func CheckBaseline(revision Revision) error {
	root, err := openProject(revision.Root, revision.FilesOnly)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	files, err := proposedFiles(revision.Files, revision.LiveLint)
	if err != nil {
		return err
	}
	return checkBaseline(root, files)
}

func openProject(directory string, filesOnly bool) (*os.Root, error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return nil, errors.New("project must have an absolute root")
	}
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, fmt.Errorf("open project root: %w", err)
	}
	if reviewpath.Excluded(resolved) || (!filesOnly && !FullWorkspaceAllowed(resolved)) {
		return nil, errors.New("project root is too broad")
	}
	return os.OpenRoot(resolved)
}

func FullWorkspaceAllowed(root string) bool {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || !filepath.IsAbs(root) || root == string(filepath.Separator) {
		return false
	}
	info, err := os.Stat(home)
	return err == nil && info.IsDir() && !beneath(root, home)
}

func beneath(directory, name string) bool {
	inside, err := reviewpath.ContainsDirectory(directory, name)
	return err != nil || inside
}

func proposedFiles(input []File, allowMissing bool) (map[string]File, error) {
	if len(input) == 0 || len(input) > 256 {
		return nil, errors.New("a proposal must change between 1 and 256 files")
	}
	files := make(map[string]File, len(input))
	for _, change := range input {
		if !sourcePath(change.Path) || (!allowMissing && change.Before == nil && change.After == nil) {
			return nil, errors.New("invalid proposed file")
		}
		if _, exists := files[change.Path]; exists {
			return nil, fmt.Errorf("repeated proposed path %q", change.Path)
		}
		for _, source := range []*string{change.Before, change.After} {
			if source != nil && (len(*source) > maxSourceFile || !utf8.ValidString(*source) || strings.ContainsRune(*source, 0)) {
				return nil, fmt.Errorf("proposed path %q must contain bounded UTF-8 text", change.Path)
			}
		}
		files[change.Path] = change
	}
	return files, nil
}

func checkBaseline(root *os.Root, files map[string]File) error {
	for name, change := range files {
		data, err := readRegular(root, name, true)
		switch {
		case change.Before == nil && errors.Is(err, fs.ErrNotExist):
		case change.Before != nil && err == nil && bytes.Equal(data, []byte(*change.Before)):
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("read proposed path %q: %w", name, err)
		default:
			return fmt.Errorf("workspace changed at %q", name)
		}
	}
	return nil
}

func noSymlinks(root *os.Root, name string) error {
	for current := name; current != "."; current = path.Dir(current) {
		info, err := root.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return errors.New("symbolic links are not review files")
		}
	}
	return nil
}

var errLinkedSource = errors.New("live source has multiple hard links")

func readRegular(root *os.Root, name string, live bool) ([]byte, error) {
	return readInspected(root, name, live, nil)
}

// Each parent is kept open while descending, since checking an entire path
// and opening it later would let a renamed parent redirect the read.
func openInputParent(root *os.Root, name string) (*os.Root, string, func(), error) {
	leaf := path.Base(name)
	directory := path.Dir(name)
	parent := root
	closeParent := func() {}
	if directory == "." {
		return parent, leaf, closeParent, nil
	}
	for part := range strings.SplitSeq(directory, "/") {
		info, err := parent.Lstat(part)
		if err != nil {
			closeParent()
			return nil, "", nil, err
		}
		if !info.IsDir() {
			closeParent()
			return nil, "", nil, errInputParent
		}
		next, err := parent.OpenRoot(part)
		closeParent()
		if err != nil {
			return nil, "", nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			_ = next.Close()
			return nil, "", nil, errInputParent
		}
		parent = next
		closeParent = func() { _ = next.Close() }
	}
	return parent, leaf, closeParent, nil
}

func readInspected(root *os.Root, name string, live bool, inspected fs.FileInfo) ([]byte, error) {
	parent, leaf, closeParent, err := openInputParent(root, name)
	if err != nil {
		return nil, err
	}
	defer closeParent()
	return readInputFile(parent, leaf, live, inspected)
}

// os.Root can follow in-root links, so compare the file we opened to the
// directory entry we inspected before reading it.
func readInputFile(parent *os.Root, leaf string, live bool, inspected fs.FileInfo) ([]byte, error) {
	if inspected == nil {
		var err error
		if inspected, err = parent.Lstat(leaf); err != nil {
			return nil, err
		}
	}
	if inspected.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("symbolic links are not review files")
	}
	file, err := parent.OpenFile(leaf, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(inspected, info) {
		return nil, errors.New("file changed while it was being read")
	}
	if !info.Mode().IsRegular() || info.Size() > maxSourceFile {
		return nil, fmt.Errorf("expected a regular file of at most %d bytes", maxSourceFile)
	}
	if live && reviewpath.HasMultipleLinks(info) {
		return nil, errLinkedSource
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSourceFile+1))
	if err == nil && len(data) > maxSourceFile {
		return nil, fmt.Errorf("file exceeds %d bytes", maxSourceFile)
	}
	return data, err
}

// workspaceInputs copies every discoverable project file, as navigation does.
func workspaceInputs(ctx context.Context) *snapshotInputs {
	return &snapshotInputs{ctx: ctx, discover: true, navigation: true, optional: func(string) bool { return true }}
}

func populate(stage string, root *os.Root, changes map[string]File, filesOnly bool, inputs *snapshotInputs) error {
	before := filepath.Join(stage, "before")
	after := filepath.Join(stage, "after")
	for _, directory := range []string{before, after} {
		if err := os.Mkdir(directory, 0700); err != nil {
			return err
		}
	}
	if inputs == nil && !filesOnly {
		inputs = workspaceInputs(context.Background())
	}
	var size int
	if inputs != nil {
		var err error
		size, err = copyInputs(stage, root, before, after, changes, inputs)
		if err != nil {
			return err
		}
	}
	for _, change := range changes {
		for _, item := range []struct {
			directory string
			text      *string
		}{{before, change.Before}, {after, change.After}} {
			if item.text == nil || (inputs != nil && inputs.afterOnly && item.directory == before) {
				continue
			}
			size += len(*item.text)
			if size > maxSourceBytes {
				return errors.New("project exceeds snapshot size limit")
			}
			if err := writeSource(item.directory, change.Path, []byte(*item.text)); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeSource replaces the directory entry rather than writing through it.
// Unchanged files share one inode between the trees, and on a case-insensitive
// volume a proposed path can name one of them under a different case.
func writeSource(directory, name string, data []byte) error {
	dest := filepath.Join(directory, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(dest), ".source-*")
	if err != nil {
		return err
	}
	_, writeErr := temporary.Write(data)
	if err := errors.Join(writeErr, temporary.Close()); err != nil {
		_ = os.Remove(temporary.Name())
		return err
	}
	if err := os.Rename(temporary.Name(), dest); err != nil {
		_ = os.Remove(temporary.Name())
		return err
	}
	return nil
}

func sourcePath(name string) bool {
	return relativePath(name) && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0 && !reviewpath.Excluded(name)
}
