package reviewtools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteSourceReplacesSharedInode(t *testing.T) {
	stage := t.TempDir()
	before, after := filepath.Join(stage, "before"), filepath.Join(stage, "after")
	if err := copyUnchanged(before, after, "pkg/main.go", []byte("original\n")); err != nil {
		t.Fatal(err)
	}
	if err := writeSource(after, "pkg/main.go", []byte("proposed\n")); err != nil {
		t.Fatal(err)
	}
	for directory, want := range map[string]string{before: "original\n", after: "proposed\n"} {
		data, err := os.ReadFile(filepath.Join(directory, "pkg", "main.go"))
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q (%v), want %q", directory, data, err, want)
		}
	}
	entries, err := os.ReadDir(filepath.Join(after, "pkg"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files were left behind: %v (%v)", entries, err)
	}
}

func TestCaptureKeepsBeforeTreeForCaseAliasedProposal(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "Probe", "")
	if _, err := os.Stat(filepath.Join(root, "probe")); err != nil {
		t.Skip("the temporary directory is case-sensitive")
	}
	writeFixture(t, root, "Main.go", "original\n")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", Before: new("original\n"), After: new("proposed\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snapshot.Close() }()
	for side, want := range map[string]string{"before": "original\n", "after": "proposed\n"} {
		data, err := snapshot.ReadFile(side, "main.go")
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q (%v), want %q", side, data, err, want)
		}
	}
}

func TestReadInspectedRefusesSwappedOrLinkedFiles(t *testing.T) {
	directory := t.TempDir()
	writeFixture(t, directory, "inspected.go", "inspected\n")
	writeFixture(t, directory, "swapped.go", "swapped\n")
	if err := os.Symlink("inspected.go", filepath.Join(directory, "link.go")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	inspected, err := root.Lstat("inspected.go")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := readInspected(root, "inspected.go", true, inspected); err != nil || string(data) != "inspected\n" {
		t.Fatalf("could not read the inspected file: %q (%v)", data, err)
	}
	if _, err := readInspected(root, "swapped.go", true, inspected); err == nil {
		t.Fatal("read a different file than the one inspected")
	}
	if _, err := readRegular(root, "link.go", false); err == nil {
		t.Fatal("followed a final symbolic link")
	}
}

func TestReadRegularRejectsLinkedParent(t *testing.T) {
	directory := t.TempDir()
	writeFixture(t, directory, "actual/nested/value.go", "original\n")
	if err := os.Symlink("actual", filepath.Join(directory, "alias")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if data, err := readRegular(root, "actual/nested/value.go", true); err != nil || string(data) != "original\n" {
		t.Fatalf("ordinary nested path: %q (%v)", data, err)
	}
	if _, err := readRegular(root, "alias/nested/value.go", true); err == nil {
		t.Fatal("followed a symbolic link in a parent directory")
	}
}
