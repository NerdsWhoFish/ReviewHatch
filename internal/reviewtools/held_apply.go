package reviewtools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
)

var errHeldBaseline = errors.New("the workspace changed during held edit application")

// ApplyHeld applies a released local revision and reports file outcomes in the
// original order. Early validation failures return nil outcomes. Installation
// failures attempt to restore preimages. A cleanup error can accompany files
// that were successfully applied.
func ApplyHeld(ctx context.Context, revision Revision) ([]bool, error) {
	if revision.FilesOnly || revision.LiveLint {
		return nil, errors.New("held edits require one project")
	}
	root, err := openProject(revision.Root, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	files, err := proposedFiles(revision.Files, false)
	if err != nil {
		return nil, err
	}
	if err := checkHeldPaths(revision.Files); err != nil {
		return nil, err
	}
	if err := checkBaseline(root, files); err != nil {
		return nil, err
	}
	return applyHeldFiles(ctx, root, revision.Files)
}

func checkHeldPaths(files []File) error {
	keys := make(map[string]bool, len(files))
	for _, file := range files {
		key := reviewpath.PortableKey(file.Path)
		if keys[key] {
			return errors.New("held files have conflicting paths")
		}
		keys[key] = true
	}
	for key := range keys {
		for directory := path.Dir(key); directory != "."; directory = path.Dir(directory) {
			if keys[directory] {
				return errors.New("held files have conflicting paths")
			}
		}
	}
	return nil
}

type heldFile struct {
	file       File
	parent     *os.Root
	close      func()
	leaf       string
	temp       string
	beforeInfo fs.FileInfo
	afterInfo  fs.FileInfo
	moved      bool
	installed  bool
}

type heldDirectory struct {
	name string
	info fs.FileInfo
}

func applyHeldFiles(ctx context.Context, root *os.Root, files []File) ([]bool, error) {
	entries := make([]heldFile, 0, len(files))
	var createdDirs []heldDirectory
	err := func() error {
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := makeHeldParents(root, path.Dir(file.Path), &createdDirs); err != nil {
				return fmt.Errorf("prepare parent of %q: %w", file.Path, err)
			}
			entry, err := stageHeldFile(root, file)
			entries = append(entries, entry)
			if err != nil {
				return fmt.Errorf("stage held file %q: %w", file.Path, err)
			}
		}
		for i := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := entries[i].install(root); err != nil {
				return fmt.Errorf("install held file %q: %w", entries[i].file.Path, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		for i := range entries {
			if err := entries[i].verify(root); err != nil {
				return fmt.Errorf("verify held file %q: %w", entries[i].file.Path, err)
			}
		}
		return nil
	}()
	failed := err != nil
	if failed {
		for i := len(entries) - 1; i >= 0; i-- {
			entry := &entries[i]
			if restoreErr := entry.rollback(); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore held file %q: %w", entry.file.Path, restoreErr))
			}
		}
	}
	applied := make([]bool, len(files))
	for i := range entries {
		entry := &entries[i]
		applied[i] = entry.installed && (!failed || entry.verify(root) == nil)
		if cleanupErr := entry.clean(root, failed); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean held file %q: %w", entry.file.Path, cleanupErr))
		}
	}
	if failed {
		for _, directory := range slices.Backward(createdDirs) {
			if removeErr := directory.remove(root); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("remove held directory %q: %w", directory.name, removeErr))
			}
		}
	}
	return applied, err
}

func makeHeldParents(root *os.Root, directory string, created *[]heldDirectory) error {
	if directory == "." {
		return nil
	}
	if err := makeHeldParents(root, path.Dir(directory), created); err != nil {
		return err
	}
	parent, leaf, closeParent, err := openInputParent(root, directory)
	if err != nil {
		return err
	}
	defer closeParent()
	info, err := parent.Lstat(leaf)
	if errors.Is(err, fs.ErrNotExist) {
		if err := parent.Mkdir(leaf, 0755); err != nil {
			return err
		}
		info, err = parent.Lstat(leaf)
		if err == nil && info.IsDir() {
			*created = append(*created, heldDirectory{name: directory, info: info})
		}
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errInputParent
	}
	return nil
}

func (directory heldDirectory) remove(root *os.Root) error {
	parent, leaf, closeParent, err := openInputParent(root, directory.name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errInputParent) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeParent()
	info, err := parent.Lstat(leaf)
	if err == nil && os.SameFile(info, directory.info) {
		err = parent.Remove(leaf)
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

func stageHeldFile(root *os.Root, file File) (heldFile, error) {
	entry := heldFile{file: file}
	parent, leaf, closeParent, err := openInputParent(root, file.Path)
	if err != nil {
		return entry, err
	}
	entry.parent, entry.leaf, entry.close = parent, leaf, closeParent
	if entry.beforeInfo, err = matchHeldFile(parent, leaf, file.Before, true, nil); err != nil {
		return entry, err
	}
	if entry.beforeInfo != nil && entry.beforeInfo.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return entry, errors.New("held application does not support special mode bits")
	}
	directory := reviewpath.HeldEditRecoveryPrefix + rand.Text()
	if err := parent.Mkdir(directory, 0700); err != nil {
		return entry, err
	}
	entry.temp = directory
	if file.After == nil {
		return entry, nil
	}
	mode := fs.FileMode(0644)
	if entry.beforeInfo != nil {
		mode = entry.beforeInfo.Mode().Perm()
	}
	stage, err := parent.OpenFile(entry.stagePath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return entry, err
	}
	if _, err = stage.WriteString(*file.After); err == nil && entry.beforeInfo != nil {
		err = stage.Chmod(mode)
	}
	if err == nil {
		entry.afterInfo, err = stage.Stat()
	}
	return entry, errors.Join(err, stage.Close())
}

func (entry *heldFile) stagePath() string  { return path.Join(entry.temp, "staged") }
func (entry *heldFile) backupPath() string { return path.Join(entry.temp, "original") }

func (entry *heldFile) reopenParent(root *os.Root) (*os.Root, func(), error) {
	parent, _, closeParent, err := openInputParent(root, entry.file.Path)
	if err != nil {
		return nil, nil, err
	}
	current, currentErr := parent.Stat(".")
	pinned, pinnedErr := entry.parent.Stat(".")
	if err := errors.Join(currentErr, pinnedErr); err != nil {
		closeParent()
		return nil, nil, err
	}
	if !os.SameFile(current, pinned) {
		closeParent()
		return nil, nil, errHeldBaseline
	}
	return parent, closeParent, nil
}

func (entry *heldFile) install(root *os.Root) error {
	parent, closeParent, err := entry.reopenParent(root)
	if err != nil {
		return err
	}
	defer closeParent()
	if _, err := matchHeldFile(parent, entry.leaf, entry.file.Before, true, entry.beforeInfo); err != nil {
		return err
	}
	if entry.file.Before != nil {
		if err := parent.Rename(entry.leaf, entry.backupPath()); err != nil {
			return err
		}
		entry.moved = true
		if _, err := matchHeldFile(parent, entry.backupPath(), entry.file.Before, true, entry.beforeInfo); err != nil {
			return err
		}
	}
	if entry.file.After != nil {
		if _, err := matchHeldFile(parent, entry.stagePath(), entry.file.After, true, entry.afterInfo); err != nil {
			return err
		}
		// Linking the staged file claims the target only while it is absent.
		if err := parent.Link(entry.stagePath(), entry.leaf); err != nil {
			return err
		}
	}
	entry.installed = true
	return nil
}

func (entry *heldFile) rollback() error {
	if entry.installed && entry.file.After != nil {
		_, err := matchHeldFile(entry.parent, entry.leaf, entry.file.After, false, entry.afterInfo)
		if err == nil {
			err = entry.parent.Remove(entry.leaf)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		entry.installed = false
	}
	if entry.moved {
		if err := entry.parent.Link(entry.backupPath(), entry.leaf); err != nil {
			return err
		}
		entry.moved, entry.installed = false, false
	}
	return nil
}

func (entry *heldFile) verify(root *os.Root) error {
	parent, closeParent, err := entry.reopenParent(root)
	if err != nil {
		return err
	}
	defer closeParent()
	_, err = matchHeldFile(parent, entry.leaf, entry.file.After, false, entry.afterInfo)
	return err
}

func (entry *heldFile) clean(root *os.Root, preserveBackup bool) error {
	if entry.close != nil {
		defer entry.close()
	}
	if entry.temp == "" {
		return nil
	}
	err := removeHeldTemp(entry.parent, entry.stagePath())
	if preserveBackup && entry.moved {
		_, closeParent, reopenErr := entry.reopenParent(root)
		if reopenErr != nil {
			return errors.Join(err, fmt.Errorf("parent directory changed (original retained as %q in staging directory %q)", path.Base(entry.backupPath()), entry.temp))
		}
		closeParent()
		return errors.Join(err, fmt.Errorf("original preserved at %q", path.Join(path.Dir(entry.file.Path), entry.backupPath())))
	}
	return errors.Join(err, removeHeldTemp(entry.parent, entry.backupPath()), entry.parent.Remove(entry.temp))
}

func removeHeldTemp(parent *os.Root, name string) error {
	err := parent.Remove(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func matchHeldFile(parent *os.Root, name string, text *string, live bool, expected fs.FileInfo) (fs.FileInfo, error) {
	info, err := parent.Lstat(name)
	if text == nil && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if text == nil || (expected != nil && (!os.SameFile(info, expected) || info.Mode() != expected.Mode())) {
		return nil, errHeldBaseline
	}
	data, err := readInputFile(parent, name, live, info)
	if err != nil {
		return nil, err
	}
	if string(data) != *text {
		return nil, errHeldBaseline
	}
	return info, nil
}
