package reviewtools

import (
	"context"
	"errors"
	"io/fs"
)

// ReadLintTargets freezes the current workspace contents of an edit batch.
// A removed path remains a project-lint target so deletions get checked too.
func ReadLintTargets(ctx context.Context, revision Revision) (Revision, error) {
	root, err := openProject(revision.Root, revision.FilesOnly)
	if err != nil {
		return Revision{}, err
	}
	defer func() { _ = root.Close() }()
	revision.LiveLint = true
	size := 0
	for index, file := range revision.Files {
		if err := ctx.Err(); err != nil {
			return Revision{}, err
		}
		if !sourcePath(file.Path) {
			return Revision{}, errors.New("invalid lint target")
		}
		data, err := readRegular(root, file.Path, true)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Revision{}, err
		}
		size += len(data)
		if size > maxSourceBytes/2 {
			return Revision{}, errors.New("lint target contents exceed the snapshot limit")
		}
		text := string(data)
		revision.Files[index].Before = &text
		revision.Files[index].After = &text
	}
	return revision, nil
}
