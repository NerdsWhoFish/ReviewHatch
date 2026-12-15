package reviewtools

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// CaptureLocalChangeSnapshot overlays the reviewed files on their merge base.
func CaptureLocalChangeSnapshot(parent context.Context, directory, project string, change LocalChange) (*Snapshot, error) {
	if !gitObjectID(change.MergeBase) {
		return nil, errors.New("invalid local review merge base")
	}
	root, err := openProject(project, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	files, err := proposedFiles(change.Files)
	if err != nil {
		return nil, err
	}
	budget := maxSourceBytes
	for name, file := range files {
		if IsBinaryLocalChange(change.Notes[name]) {
			files[name] = File{Path: name}
			continue
		}
		for _, text := range []*string{file.Before, file.After} {
			if text != nil {
				budget -= len(*text)
			}
		}
	}
	return publishSnapshot(directory, root.Name(), files, func(stage string) error {
		if err := populate(stage, nil, files, true, nil); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		if err := copyLocalChangeContext(ctx, stage, root, change.MergeBase, files, budget); err != nil {
			return err
		}
		return parent.Err()
	})
}

func copyLocalChangeContext(ctx context.Context, stage string, root *os.Root, base string, files map[string]File, budget int) error {
	before, after := filepath.Join(stage, "before"), filepath.Join(stage, "after")
	tree, err := localTree(ctx, root.Name(), base)
	incomplete := err != nil
	names := make([]string, 0, len(tree))
	for name, entry := range tree {
		if _, changed := files[name]; !changed && sourcePath(name) &&
			(entry.mode == "100644" || entry.mode == "100755") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	count := len(files)
	for _, name := range names {
		if ctx.Err() != nil || count >= maxSourceFiles || budget <= 0 {
			incomplete = true
			break
		}
		data, copied, err := readInput(root, name, false, false, count, budget, "")
		if err != nil {
			return err
		}
		object := tree[name].object
		hash := gitBlobHasher(int64(len(data)), len(object))
		_, _ = hash.Write(data)
		if !copied || hex.EncodeToString(hash.Sum(nil)) != object {
			// A saved review may be reopened after the worktree has moved on.
			data, err = localGit(ctx, root.Name(), min(budget, maxSourceFile), "cat-file", "blob", object)
			if err != nil {
				incomplete = true
				continue
			}
		}
		if err := writeSource(before, name, data); err != nil {
			return err
		}
		dst := filepath.Join(after, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := os.Link(filepath.Join(before, filepath.FromSlash(name)), dst); err != nil {
			return err
		}
		count++
		budget -= len(data)
	}
	if incomplete {
		return os.WriteFile(filepath.Join(stage, incompleteNavigation), nil, 0600)
	}
	return nil
}
