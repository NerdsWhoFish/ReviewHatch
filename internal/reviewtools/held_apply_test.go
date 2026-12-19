package reviewtools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestApplyHeldCreatesUpdatesAndDeletes(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "existing.txt", "old")
	writeFixture(t, root, "remove.txt", "remove")
	if err := os.Chmod(filepath.Join(root, "existing.txt"), 0750); err != nil {
		t.Fatal(err)
	}
	revision := Revision{Root: root, Files: []File{
		{Path: "existing.txt", Before: new("old"), After: new("updated")},
		{Path: "nested/path/create.txt", After: new("new")},
		{Path: "remove.txt", Before: new("remove")},
	}}
	applied, err := ApplyHeld(t.Context(), revision)
	if err != nil || !slices.Equal(applied, []bool{true, true, true}) {
		t.Fatalf("apply outcomes %v, error %v", applied, err)
	}
	assertHeldContents(t, root, "existing.txt", "updated")
	assertHeldContents(t, root, "nested/path/create.txt", "new")
	if _, err := os.Lstat(filepath.Join(root, "remove.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed file: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "existing.txt"))
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatalf("existing permissions: %v (%v)", info, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected root entries: %v (%v)", entries, err)
	}
}

func TestApplyHeldRejectsStaleAndLinkedBaselines(t *testing.T) {
	for _, kind := range []string{"stale", "symlink", "hardlink", "parent-symlink"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, "target.txt", "original")
			change := File{Path: "target.txt", Before: new("original"), After: new("updated")}
			switch kind {
			case "stale":
				change.Before = new("older")
			case "symlink":
				if err := os.Symlink("target.txt", filepath.Join(root, "link.txt")); err != nil {
					t.Fatal(err)
				}
				change.Path = "link.txt"
			case "hardlink":
				if err := os.Link(filepath.Join(root, "target.txt"), filepath.Join(root, "other.txt")); err != nil {
					t.Fatal(err)
				}
			case "parent-symlink":
				writeFixture(t, root, "actual/value.txt", "original")
				if err := os.Symlink("actual", filepath.Join(root, "alias")); err != nil {
					t.Fatal(err)
				}
				change.Path = "alias/value.txt"
			}
			otherChange := File{Path: "unrelated.txt", After: new("new")}
			_, err := ApplyHeld(t.Context(), Revision{Root: root, Files: []File{otherChange, change}})
			if err == nil {
				t.Fatal("applied despite an invalid baseline")
			}
			assertHeldContents(t, root, "target.txt", "original")
			if _, err := os.Lstat(filepath.Join(root, otherChange.Path)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("changed another file: %v", err)
			}
		})
	}
}

type heldWriteContext struct {
	context.Context
	onCheck func()
}

func (ctx heldWriteContext) Err() error {
	ctx.onCheck()
	return ctx.Context.Err()
}

func TestApplyHeldRollsBackWhenCancelledAfterFirstInstall(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "first.txt", "before")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	interrupted := heldWriteContext{ctx, func() {
		if contents, err := os.ReadFile(filepath.Join(root, "first.txt")); err == nil && string(contents) == "after" {
			cancel()
		}
	}}
	applied, err := ApplyHeld(interrupted, Revision{Root: root, Files: []File{
		{Path: "first.txt", Before: new("before"), After: new("after")},
		{Path: "nested/second.txt", After: new("new")},
	}})
	if !errors.Is(err, context.Canceled) || !slices.Equal(applied, []bool{false, false}) {
		t.Fatalf("expected batch cancellation after first install, got %v (%v)", applied, err)
	}
	assertHeldContents(t, root, "first.txt", "before")
	if _, err := os.Lstat(filepath.Join(root, "nested")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("left an unapplied target or staging directory: %v", err)
	}
}

func TestApplyHeldVerificationFailurePreservesConcurrentChangeAndPreimage(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "first.txt", "before")
	writeFixture(t, root, "second.txt", "original")
	changed := heldWriteContext{t.Context(), func() {
		if contents, err := os.ReadFile(filepath.Join(root, "second.txt")); err == nil && string(contents) == "after" {
			writeFixture(t, root, "second.txt", "external")
		}
	}}
	applied, err := ApplyHeld(changed, Revision{Root: root, Files: []File{
		{Path: "first.txt", Before: new("before"), After: new("after")},
		{Path: "second.txt", Before: new("original"), After: new("after")},
	}})
	if !errors.Is(err, errHeldBaseline) || !slices.Equal(applied, []bool{false, false}) {
		t.Fatalf("expected verification failure, got %v (%v)", applied, err)
	}
	assertHeldContents(t, root, "first.txt", "before")
	assertHeldContents(t, root, "second.txt", "external")
	backups, globErr := filepath.Glob(filepath.Join(root, ".reviewhatch-apply-*", "original"))
	if globErr != nil || len(backups) != 1 {
		t.Fatalf("expected one preserved preimage, got %v (%v)", backups, globErr)
	}
	backup, relErr := filepath.Rel(root, backups[0])
	if relErr != nil || !strings.Contains(err.Error(), fmt.Sprintf("original preserved at %q", backup)) {
		t.Fatalf("error did not identify the recovery file: %v", err)
	}
	assertHeldContents(t, root, backup, "original")
}

func TestApplyHeldRestoresOriginalWhenInstalledUpdateDisappears(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "update.txt", "original")
	target := filepath.Join(root, "update.txt")
	changed := heldWriteContext{t.Context(), func() {
		if contents, err := os.ReadFile(target); err == nil && string(contents) == "after" {
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
		}
	}}
	applied, err := ApplyHeld(changed, Revision{Root: root, Files: []File{
		{Path: "update.txt", Before: new("original"), After: new("after")},
	}})
	if !errors.Is(err, fs.ErrNotExist) || !slices.Equal(applied, []bool{false}) {
		t.Fatalf("expected missing update to trigger rollback, got %v (%v)", applied, err)
	}
	assertHeldContents(t, root, "update.txt", "original")
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected root entries after restoring original: %v (%v)", entries, err)
	}
}

func TestApplyHeldDetectsReplacedParentWhenVerifyingDeletion(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "project/remove.txt", "original")
	replaced := false
	changed := heldWriteContext{t.Context(), func() {
		if _, err := os.Lstat(filepath.Join(root, "project/remove.txt")); !replaced && errors.Is(err, fs.ErrNotExist) {
			if err := os.Rename(filepath.Join(root, "project"), filepath.Join(root, "renamed")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "project"), 0755); err != nil {
				t.Fatal(err)
			}
			replaced = true
		}
	}}
	applied, err := ApplyHeld(changed, Revision{Root: root, Files: []File{
		{Path: "project/remove.txt", Before: new("original")},
	}})
	if !replaced || !errors.Is(err, errHeldBaseline) || !slices.Equal(applied, []bool{false}) {
		t.Fatalf("expected replaced parent to prevent release, got %v (%v)", applied, err)
	}
	assertHeldContents(t, root, "renamed/remove.txt", "original")
	if _, err := os.Lstat(filepath.Join(root, "project/remove.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restored over the replacement workspace: %v", err)
	}
}

func assertHeldContents(t *testing.T, root, name, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(data) != want {
		t.Fatalf("%s: got %q (%v), want %q", name, data, err, want)
	}
}

func TestHeldOriginalRecoveryAfterParentRenameAndCollision(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "project/remove.txt", "original")
	replaced := false
	changed := heldWriteContext{t.Context(), func() {
		if _, err := os.Lstat(filepath.Join(root, "project/remove.txt")); !replaced && errors.Is(err, fs.ErrNotExist) {
			if err := os.Rename(filepath.Join(root, "project"), filepath.Join(root, "renamed")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "project"), 0755); err != nil {
				t.Fatal(err)
			}
			writeFixture(t, root, "renamed/remove.txt", "external")
			replaced = true
		}
	}}
	applied, err := ApplyHeld(changed, Revision{Root: root, Files: []File{{Path: "project/remove.txt", Before: new("original")}}})
	backup, globErr := filepath.Glob(filepath.Join(root, "renamed", ".reviewhatch-apply-*", "original"))
	if err == nil || !replaced || !slices.Equal(applied, []bool{false}) || globErr != nil || len(backup) != 1 {
		t.Fatalf("expected retained backup: applied %v, error %v, backups %v (%v)", applied, err, backup, globErr)
	}
	stage := filepath.Base(filepath.Dir(backup[0]))
	if !strings.Contains(err.Error(), stage) || strings.Contains(err.Error(), "project/"+stage) {
		t.Fatalf("recovery message names the wrong parent: %v", err)
	}
	assertHeldContents(t, root, "renamed/remove.txt", "external")
	assertHeldContents(t, root, filepath.Join("renamed", stage, "original"), "original")
}
