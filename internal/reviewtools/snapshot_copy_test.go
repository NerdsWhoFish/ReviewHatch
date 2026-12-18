package reviewtools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCopyConcurrentlyCopiesEachInputOnce(t *testing.T) {
	names := make([]string, 500)
	for index := range names {
		names[index] = fmt.Sprintf("file-%03d.go", index)
	}
	var mu sync.Mutex
	copied := make(map[string]int)
	stopped, err := copyConcurrently(t.Context(), names, func(name string) error {
		mu.Lock()
		copied[name]++
		mu.Unlock()
		return nil
	})
	if stopped != nil || err != nil || len(copied) != len(names) {
		t.Fatalf("copied %d of %d: %v, %v", len(copied), len(names), stopped, err)
	}
	for name, times := range copied {
		if times != 1 {
			t.Fatalf("%s copied %d times", name, times)
		}
	}
}

func TestCopyConcurrentlyStopsOnFailureAndCancellation(t *testing.T) {
	names := make([]string, 10000)
	for index := range names {
		names[index] = fmt.Sprintf("file-%05d.go", index)
	}
	failure := errors.New("copy failed")
	var calls atomic.Int64
	_, err := copyConcurrently(t.Context(), names, func(string) error {
		calls.Add(1)
		return failure
	})
	if !errors.Is(err, failure) || calls.Load() == int64(len(names)) {
		t.Fatalf("a failure did not stop dispatch: %v after %d calls", err, calls.Load())
	}

	ctx, cancel := context.WithCancel(t.Context())
	calls.Store(0)
	stopped, err := copyConcurrently(ctx, names, func(string) error {
		if calls.Add(1) == 10 {
			cancel()
		}
		return nil
	})
	if !errors.Is(stopped, context.Canceled) || err != nil || calls.Load() == int64(len(names)) {
		t.Fatalf("cancellation did not stop dispatch: %v, %v after %d calls", stopped, err, calls.Load())
	}
}

func TestNavigationCaptureCopiesWholeProjectConcurrently(t *testing.T) {
	root := t.TempDir()
	runSnapshotGit(t, root, "init", "-q")
	for index := range 200 {
		writeFixture(t, root, fmt.Sprintf("pkg%02d/file%03d.go", index%20, index), fmt.Sprintf("package pkg // %d\n", index))
	}
	before, after := "package main\n", "package main // edited\n"
	writeFixture(t, root, "main.go", before)
	servers := []LSPProfile{{Name: "go", Command: []string{"/usr/bin/true"}, Files: []string{"**/*.go"}, LanguageID: "go"}}
	snapshot, err := CaptureForReview(t.Context(), filepath.Join(t.TempDir(), "snapshot"),
		Revision{Root: root, Files: []File{{Path: "main.go", Before: &before, After: &after}}}, servers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	if snapshot.NavigationLimited() {
		t.Fatal("a small project was marked limited")
	}
	for index := range 200 {
		name := fmt.Sprintf("pkg%02d/file%03d.go", index%20, index)
		for _, side := range []string{"before", "after"} {
			data, err := snapshot.ReadFile(side, name)
			if err != nil || string(data) != fmt.Sprintf("package pkg // %d\n", index) {
				t.Fatalf("%s/%s = %q, %v", side, name, data, err)
			}
		}
	}
	tree, _ := snapshot.tree("before")
	if _, err := os.Stat(filepath.Join(tree, "main.go")); err != nil {
		t.Fatal("the before side lost the changed file")
	}
}
