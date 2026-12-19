package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

const reviewerFileChunkBytes = 24 << 10

func reviewerReadFile(turn review.ReviewerTurn, path string, offset int64) (bool, string) {
	if offset < 0 {
		return false, "The byte offset must be non-negative."
	}
	file, err := openReviewerFile(turn, path)
	if err != nil {
		return false, "The file is unavailable to this reviewer."
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, "Only regular project or evidence files can be read."
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return false, "The byte offset is invalid."
	}
	data, err := io.ReadAll(io.LimitReader(file, reviewerFileChunkBytes+1))
	if err != nil {
		return false, "The requested file chunk could not be read."
	}
	if len(data) > reviewerFileChunkBytes {
		return true, fmt.Sprintf("%s\n\nMore bytes available at offset %d.", data[:reviewerFileChunkBytes], offset+reviewerFileChunkBytes)
	}
	return true, string(data)
}

func openReviewerFile(turn review.ReviewerTurn, path string) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if turn.EvidencePath != "" && path == turn.EvidencePath {
		return os.OpenFile(path, flags|syscall.O_NOFOLLOW, 0)
	}
	if !filepath.IsLocal(path) {
		return nil, errors.New("reviewer path is outside the project")
	}
	root, err := os.OpenRoot(turn.Root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenFile(path, flags, 0)
}

func reviewerListDirectory(directory, path string) (bool, string) {
	if !filepath.IsLocal(path) {
		return false, "Use a directory path relative to the project."
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return false, "The reviewer project is unavailable."
	}
	defer func() { _ = root.Close() }()
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, "The requested directory is unavailable."
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.IsDir() {
		return false, "Use a directory path relative to the project."
	}
	entries, err := file.ReadDir(100)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, "Could not list the requested directory."
	}
	var names strings.Builder
	for _, entry := range entries {
		names.WriteString(entry.Name())
		if entry.IsDir() {
			names.WriteByte('/')
		}
		names.WriteByte('\n')
	}
	return true, names.String()
}
