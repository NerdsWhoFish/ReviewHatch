package reviewtools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPRSnapshotKeepsExactSidesAndSkipsLinks(t *testing.T) {
	old := prArchiveFixture(t, []prArchiveEntry{
		{name: "release-abc/old.go", body: "archive expanded the old LFS pointer"},
		{name: "release-abc/shared.go", body: "shared old source"},
		{name: "release-abc/.env", body: "excluded"},
		{name: "release-abc/link.go", link: "../../outside.go"},
	})
	newSide := prArchiveFixture(t, []prArchiveEntry{
		{name: "release-def/shared.go", body: "shared new source"},
	})
	verified := PRSnapshotFiles{
		Before: map[string]string{"old.go": "old revision"},
		After:  map[string]string{"new.go": "new revision"},
	}
	snapshot, err := CapturePRSnapshot(t.Context(), filepath.Join(t.TempDir(), "pr"), []string{"new.go", ".env"}, verified,
		func(_ context.Context, side string) (io.ReadCloser, error) {
			if side == "old" {
				return io.NopCloser(bytes.NewReader(old)), nil
			}
			return io.NopCloser(bytes.NewReader(newSide)), nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ side, path, body string }{
		{"old", "old.go", "old revision"},
		{"new", "new.go", "new revision"},
		{"old", "shared.go", "shared old source"},
		{"new", "shared.go", "shared new source"},
	} {
		data, err := snapshot.ReadFile(item.side, item.path)
		if err != nil || string(data) != item.body {
			t.Fatalf("%s %s: got %q, %v", item.side, item.path, data, err)
		}
	}
	for _, name := range []string{".env", "link.go"} {
		if _, err := os.Lstat(filepath.Join(snapshot.directory, "before", name)); !os.IsNotExist(err) {
			t.Errorf("unexpected entry in source snapshot: %s", name)
		}
	}
	if changed, err := snapshot.changedPaths(); err != nil || !slices.Equal(changed, []string{"new.go"}) {
		t.Fatalf("changed paths: got %v, %v", changed, err)
	}
}

func TestPRSnapshotRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	archive := prArchiveFixture(t, []prArchiveEntry{{name: "release-abc/../outside.go", body: "unsafe"}})
	if err := extractPRArchive(t.Context(), bytes.NewReader(archive), root, nil); err == nil {
		t.Fatal("archive accepted a path outside the revision root")
	}
}

func TestPRSnapshotReadsLargeArchiveWithoutCopyingOversizedFiles(t *testing.T) {
	root := t.TempDir()
	archive := prArchiveFixture(t, []prArchiveEntry{
		{name: "release-abc/large.bin", size: maxSourceBytes / 2},
		{name: "release-abc/main.go", body: "package main\n"},
	})
	if err := extractPRArchive(t.Context(), bytes.NewReader(archive), root, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "main.go"))
	if err != nil || string(data) != "package main\n" {
		t.Fatalf("source after large archive entry was not captured: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "large.bin")); !os.IsNotExist(err) {
		t.Fatalf("oversized archive entry reached the snapshot: %v", err)
	}
}

type prArchiveEntry struct {
	name string
	body string
	link string
	size int64
}

type zeroArchiveReader struct{}

func (zeroArchiveReader) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func prArchiveFixture(t *testing.T, entries []prArchiveEntry) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: 0600, Typeflag: tar.TypeReg, Size: int64(len(entry.body))}
		var content io.Reader = bytes.NewBufferString(entry.body)
		if entry.size != 0 {
			header.Size = entry.size
			content = zeroArchiveReader{}
		}
		if entry.link != "" {
			header.Typeflag, header.Linkname = tar.TypeSymlink, entry.link
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := io.CopyN(tarWriter, content, header.Size); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}
