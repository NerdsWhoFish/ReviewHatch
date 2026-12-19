package agenthook

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
)

const (
	maxRevisionBytes = 8 << 20
	maxFiles         = 256
)

type File struct {
	Path   string
	Before *string
	After  *string
}

type previewWorkspace struct {
	root       *os.Root
	workingDir string
	nativeCWD  string
	authorize  func(string) error
	ignore     func(string) bool
	omitted    bool
}

// Only fixed, content-free preview messages may be returned to a native caller.
type previewError string

func (e previewError) Error() string { return string(e) }

func PreviewFailureReason(err error) (string, bool) {
	reason, ok := errors.AsType[previewError](err)
	return string(reason), ok
}

const ErrOutsideRoot = previewError("edit path is outside the approved root")

func (event Event) Prepare(approvedRoot string) ([]File, error) {
	files, _, err := event.prepare(approvedRoot, nil, nil)
	return files, err
}

func (event Event) PrepareScoped(root string, authorize func(string) error) ([]File, error) {
	files, _, err := event.PrepareFiltered(root, authorize, nil)
	return files, err
}

// PrepareFiltered reports whether an ignored target was omitted from the preview.
func (event Event) PrepareFiltered(root string, authorize func(string) error, ignore func(string) bool) ([]File, bool, error) {
	if authorize == nil {
		return nil, false, previewError("scoped preview requires authorization for each path")
	}
	return event.prepare(root, authorize, ignore)
}

func (event Event) prepare(approvedRoot string, authorize func(string) error, ignore func(string) bool) ([]File, bool, error) {
	if event.Name != PreToolUse || !event.IsEdit() {
		return nil, false, previewError("native hook does not describe a supported pre-tool edit")
	}
	if !filepath.IsAbs(approvedRoot) {
		return nil, false, previewError("preview requires an absolute approved root")
	}
	canonicalRoot, err := filepath.EvalSymlinks(approvedRoot)
	if err != nil {
		return nil, false, previewError("could not resolve the approved root")
	}
	canonicalCWD, err := filepath.EvalSymlinks(event.CWD)
	if err != nil || (authorize == nil && !containsPath(canonicalRoot, canonicalCWD)) {
		return nil, false, previewError("native working directory is outside the approved root")
	}
	root, err := os.OpenRoot(canonicalRoot)
	if err != nil {
		return nil, false, previewError("could not open the approved root")
	}
	defer func() { _ = root.Close() }()
	workspace := previewWorkspace{root: root, workingDir: canonicalCWD, nativeCWD: event.CWD, authorize: authorize, ignore: ignore}
	if event.Host == Codex {
		patch, err := event.patchCommand()
		if err != nil {
			return nil, false, err
		}
		files, err := workspace.previewPatch(patch)
		return files, workspace.omitted, err
	}
	files, err := workspace.previewClaude(event.ToolName, event.ToolInput)
	return files, workspace.omitted, err
}

func (event Event) patchCommand() (string, error) {
	var input struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(event.ToolInput, &input) != nil || input.Command == "" {
		return "", previewError("codex edit requires an apply_patch command")
	}
	return input.Command, nil
}

func containsPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func (w previewWorkspace) path(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "\\\x00\r\n") {
		return "", previewError("edit path is invalid")
	}
	for segment := range strings.SplitSeq(raw, "/") {
		if segment == ".." || strings.EqualFold(segment, ".git") {
			return "", previewError("edit path contains a restricted component")
		}
	}
	path := raw
	if !filepath.IsAbs(path) {
		path = filepath.Join(w.workingDir, path)
	} else if w.nativeCWD != w.workingDir && containsPath(w.nativeCWD, path) {
		// Some hosts report a logical cwd, such as macOS's /var alias.
		rel, _ := filepath.Rel(w.nativeCWD, path)
		path = filepath.Join(w.workingDir, rel)
	}
	rel, err := filepath.Rel(w.root.Name(), path)
	if reviewpath.Excluded(path) {
		return "", previewError("edit path is excluded from review")
	}
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", ErrOutsideRoot
	}
	if w.authorize != nil {
		if err := w.authorize(path); err != nil {
			return "", err
		}
	}
	return filepath.ToSlash(rel), nil
}

func (w previewWorkspace) checkParents(path string) error {
	parts := strings.Split(path, "/")
	for index := 1; index < len(parts); index++ {
		parent, err := w.root.Lstat(strings.Join(parts[:index], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			return fs.ErrNotExist
		}
		if err != nil || !parent.IsDir() {
			return previewError("edit path crosses a symbolic link or non-directory")
		}
	}
	return nil
}

func (w previewWorkspace) ignored(path string) bool {
	if w.ignore == nil || !w.ignore(filepath.Join(w.root.Name(), path)) {
		return false
	}
	if err := w.checkParents(path); err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	info, err := w.root.Lstat(path)
	return errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode().IsRegular() && !reviewpath.HasMultipleLinks(info)
}

func (w previewWorkspace) read(path string, limit int) (*string, error) {
	if err := w.checkParents(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	info, err := w.root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, previewError("edit target must be a regular text file within the preview size limit")
	}
	if reviewpath.HasMultipleLinks(info) {
		return nil, previewError("edit target has multiple hard links")
	}
	// Nonblocking open prevents a concurrent FIFO replacement from stalling.
	file, err := w.root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, previewError("could not open edit target within the approved root")
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, previewError("edit target changed during preview")
	}
	content, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(content) > limit || !utf8.Valid(content) || strings.ContainsRune(string(content), 0) {
		return nil, previewError("could not read a text baseline within the preview size limit")
	}
	before := string(content)
	return &before, nil
}

type claudeReplacement struct {
	Old *string `json:"old_string"`
	New *string `json:"new_string"`
	All bool    `json:"replace_all"`
}

func (w *previewWorkspace) previewClaude(tool string, raw json.RawMessage) ([]File, error) {
	var input struct {
		Path     string              `json:"file_path"`
		Notebook string              `json:"notebook_path"`
		Content  *string             `json:"content"`
		Edits    []claudeReplacement `json:"edits"`
		claudeReplacement
	}
	if json.Unmarshal(raw, &input) != nil {
		return nil, previewError("invalid Claude file tool input")
	}
	if tool == "NotebookEdit" {
		input.Path = input.Notebook
	}
	path, err := w.path(input.Path)
	if err != nil {
		return nil, err
	}
	if w.ignored(path) {
		w.omitted = true
		return nil, nil
	}
	if tool == "NotebookEdit" {
		// Claude Code reserializes the notebook, so no preview can match its bytes.
		return nil, previewError("notebook cell edits cannot be previewed exactly; write the complete notebook with the Write tool instead")
	}
	before, err := w.read(path, maxRevisionBytes)
	if err != nil {
		return nil, err
	}
	remaining := maxRevisionBytes
	if before != nil {
		remaining -= len(*before)
	}
	if tool == "Write" {
		if input.Content == nil || len(*input.Content) > remaining || strings.ContainsRune(*input.Content, 0) {
			return nil, previewError("write tool needs text content within the preview size limit")
		}
		return []File{{Path: path, Before: before, After: input.Content}}, nil
	}
	if before == nil {
		return nil, previewError("edit tool requires an existing text file")
	}
	edits := input.Edits
	if tool == "Edit" {
		edits = []claudeReplacement{input.claudeReplacement}
	}
	if len(edits) == 0 || len(edits) > maxFiles {
		return nil, previewError("edit tool needs replacement text")
	}
	after := *before
	for _, replacement := range edits {
		after, err = replacement.apply(after, remaining)
		if err != nil {
			return nil, err
		}
	}
	return []File{{Path: path, Before: before, After: &after}}, nil
}

func (r claudeReplacement) apply(before string, limit int) (string, error) {
	if r.Old == nil || *r.Old == "" || r.New == nil || strings.ContainsRune(*r.New, 0) {
		return "", previewError("edit tool requires a nonempty exact match and replacement text")
	}
	matches := strings.Count(before, *r.Old)
	if matches == 0 || (!r.All && matches != 1) {
		return "", previewError("edit tool text does not match the file unambiguously")
	}
	if int64(len(before))+int64(matches)*int64(len(*r.New)-len(*r.Old)) > int64(limit) {
		return "", previewError("edit tool exceeds the preview size limit")
	}
	return strings.ReplaceAll(before, *r.Old, *r.New), nil
}
