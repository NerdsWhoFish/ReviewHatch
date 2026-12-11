package reviewtools

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Each PR side has a separate archive and source budget.
const maxPRArchiveBytes = maxSourceBytes

var ErrPRArchiveLimit = errors.New("GitHub source archive exceeds the per-revision size limit")

// PRSnapshotFiles contains independently verified Git blob text keyed by its
// path on each side, including the previous path of a renamed file.
type PRSnapshotFiles struct {
	Before map[string]string
	After  map[string]string
}

// CapturePRSnapshot uses the exact diff bytes for changed text and archives
// for surrounding source. GitHub can expand LFS pointers in archives.
func CapturePRSnapshot(ctx context.Context, directory string, changedPaths []string, verified PRSnapshotFiles,
	openArchive func(context.Context, string) (io.ReadCloser, error),
) (*Snapshot, error) {
	paths := make([]string, 0, len(changedPaths))
	for _, name := range changedPaths {
		if sourcePath(name) {
			paths = append(paths, name)
		}
	}
	if snapshot, err := OpenSnapshot(directory); err == nil {
		return snapshot, nil
	}
	stage, err := os.MkdirTemp(filepath.Dir(directory), ".pr-snapshot-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	for _, side := range []struct {
		snapshot, archive string
		verified          map[string]string
	}{
		{"before", "old", verified.Before}, {"after", "new", verified.After},
	} {
		root := filepath.Join(stage, side.snapshot)
		if err := os.Mkdir(root, 0700); err != nil {
			return nil, err
		}
		archive, err := openArchive(ctx, side.archive)
		if err != nil {
			return nil, err
		}
		err = errors.Join(extractPRArchive(ctx, archive, root, side.verified), archive.Close())
		if err != nil {
			return nil, err
		}
	}
	manifest, err := json.Marshal(paths)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "changes.json"), manifest, 0600); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.Rename(stage, directory); err != nil {
		if snapshot, openErr := OpenSnapshot(directory); openErr == nil {
			return snapshot, nil
		}
		return nil, err
	}
	return OpenSnapshot(directory)
}

func extractPRArchive(ctx context.Context, archive io.Reader, directory string, verified map[string]string) error {
	compressed := &io.LimitedReader{R: archive, N: maxPRArchiveBytes + 1}
	reader, err := gzip.NewReader(compressed)
	if err != nil {
		return errors.New("invalid PR source archive")
	}
	defer func() { _ = reader.Close() }()
	expanded := &io.LimitedReader{R: reader, N: maxPRArchiveBytes + 1}
	tarReader := tar.NewReader(expanded)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	prefix := ""
	remaining, files := int64(maxPRArchiveBytes), 0
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := tarReader.Next()
		if expanded.N == 0 || compressed.N == 0 {
			return ErrPRArchiveLimit
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || count >= maxSourceFiles {
			return errors.New("invalid or oversized PR source archive")
		}
		// GitHub includes global PAX metadata, such as the commit comment.
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := strings.TrimSuffix(header.Name, "/")
		if !relativePath(name) {
			return errors.New("PR source archive contains an unsafe path")
		}
		top, relative, nested := strings.Cut(name, "/")
		if prefix == "" {
			prefix = top
		}
		if top != prefix || (!nested && header.Typeflag != tar.TypeDir) {
			return errors.New("PR source archive must contain one root directory")
		}
		// Tools receive regular source files only. Links, special files and
		// excluded credential or build paths never enter either workspace.
		if !nested || !sourcePath(relative) || header.Typeflag != tar.TypeReg || header.Size > maxSourceFile {
			continue
		}
		if _, present := verified[relative]; present {
			continue
		}
		if header.Size > remaining {
			return ErrPRArchiveLimit
		}
		if err := writeArchiveSource(root, relative, tarReader, header.Size); err != nil {
			return err
		}
		remaining -= header.Size
		files++
	}
	_, err = io.Copy(io.Discard, expanded)
	if expanded.N == 0 || compressed.N == 0 {
		return ErrPRArchiveLimit
	}
	if err != nil || prefix == "" {
		return errors.New("invalid or oversized PR source archive")
	}
	if files+len(verified) > maxSourceFiles {
		return errors.New("PR snapshot exceeds the source file limit")
	}
	for name, source := range verified {
		if err := ctx.Err(); err != nil {
			return err
		}
		if int64(len(source)) > remaining {
			return ErrPRArchiveLimit
		}
		if !sourcePath(name) || len(source) > maxSourceFile {
			return errors.New("invalid or oversized verified PR source")
		}
		if err := writeArchiveSource(root, name, strings.NewReader(source), int64(len(source))); err != nil {
			return err
		}
		remaining -= int64(len(source))
	}
	return ctx.Err()
}

func writeArchiveSource(root *os.Root, name string, data io.Reader, size int64) error {
	if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
		return errors.New("cannot create PR source directory")
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("PR source archive contains duplicate or conflicting paths")
	}
	_, copyErr := io.CopyN(file, data, size)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return errors.New("cannot extract PR source file")
	}
	return nil
}
