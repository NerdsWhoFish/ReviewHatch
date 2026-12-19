package agenthook

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestClaudePreview(t *testing.T) {
	root := t.TempDir()
	writeBaseline(t, root, "file.txt", "a\r\na\r\n")
	for _, tc := range []struct {
		tool  string
		args  map[string]any
		want  File
		valid bool
	}{
		{tool: "Write", args: map[string]any{"file_path": filepath.Join(root, "new.txt"), "content": ""}, want: File{Path: "new.txt", After: new("")}, valid: true},
		{tool: "Write", args: map[string]any{"file_path": "file.txt", "content": "replacement"}, want: File{Path: "file.txt", Before: new("a\r\na\r\n"), After: new("replacement")}, valid: true},
		{tool: "Edit", args: map[string]any{"file_path": "file.txt", "old_string": "a", "new_string": "b", "replace_all": true}, want: File{Path: "file.txt", Before: new("a\r\na\r\n"), After: new("b\r\nb\r\n")}, valid: true},
		{
			tool: "MultiEdit",
			args: map[string]any{"file_path": "file.txt", "edits": []map[string]any{
				{"old_string": "a", "new_string": "b", "replace_all": true},
				{"old_string": "b\r\nb", "new_string": "c"},
			}},
			want:  File{Path: "file.txt", Before: new("a\r\na\r\n"), After: new("c\r\n")},
			valid: true,
		},
		{tool: "Edit", args: map[string]any{"file_path": "file.txt", "old_string": "a", "new_string": "b"}},
		{tool: "Edit", args: map[string]any{"file_path": "missing", "old_string": "a", "new_string": "b"}},
		{tool: "Write", args: map[string]any{"file_path": "new.txt"}},
	} {
		files, err := previewEvent(t, Claude, tc.tool, root, tc.args).Prepare(root)
		if tc.valid {
			if err != nil || !reflect.DeepEqual(files, []File{tc.want}) {
				t.Errorf("%s produced %+v, %v", tc.tool, files, err)
			}
		} else if err == nil || files != nil {
			t.Errorf("%s accepted an unsupported edit: %+v, %v", tc.tool, files, err)
		}
	}
	assertFile(t, root, "file.txt", new("a\r\na\r\n"))
	assertFile(t, root, "new.txt", nil)
}

func TestClaudeNotebookEditIsDeniedUnlessIgnored(t *testing.T) {
	root := t.TempDir()
	writeBaseline(t, root, "book.ipynb", `{"cells":[]}`)
	event := previewEvent(t, Claude, "NotebookEdit", root, map[string]any{"notebook_path": "book.ipynb", "new_source": "x", "cell_id": "a"})
	if !event.IsEdit() {
		t.Fatal("NotebookEdit must enter the edit hook path")
	}
	files, err := event.Prepare(root)
	if reason, ok := PreviewFailureReason(err); !ok || files != nil || !strings.Contains(reason, "Write tool") {
		t.Fatalf("NotebookEdit preview = %+v, %v", files, err)
	}
	ignored, omitted, err := event.PrepareFiltered(root, func(string) error { return nil }, func(path string) bool { return filepath.Base(path) == "book.ipynb" })
	if err != nil || ignored != nil || !omitted {
		t.Fatalf("ignored notebook = %+v, %v", ignored, err)
	}
	assertFile(t, root, "book.ipynb", new(`{"cells":[]}`))
}

const samplePatch = `*** Begin Patch
*** Update File: keep.txt
@@ section
-one
+two
 unchanged
@@
-end
+done
*** End of File
*** Add File: nested/new.txt
+first
+
*** Delete File: delete.txt
*** Update File: old-name.txt
*** Move to: new-name.txt
@@
-old
+new
*** End Patch`

func TestCodexMultifilePreview(t *testing.T) {
	root := t.TempDir()
	setupPatchFixtures(t, root)
	files, err := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": samplePatch}).Prepare(root)
	want := []File{
		{Path: "keep.txt", Before: new("section\r\none\nunchanged\rend"), After: new("section\r\ntwo\r\nunchanged\rdone\r\n")},
		{Path: "nested/new.txt", After: new("first\n\n")},
		{Path: "delete.txt", Before: new("remove\n")},
		{Path: "old-name.txt", Before: new("old\n")},
		{Path: "new-name.txt", After: new("new\n")},
	}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("patch preview produced %+v, %v", files, err)
	}
	for _, entry := range files {
		assertFile(t, root, entry.Path, entry.Before)
	}
}

const repeatedUpdatePatch = `*** Begin Patch
*** Update File: keep.txt
@@
-one
+first edit
*** Update File: old-name.txt
@@
-old
+changed
*** Update File: keep.txt
@@
-first edit
+second edit
*** End Patch`

func TestCodexRepeatedUpdatesUsePreviousResult(t *testing.T) {
	root := t.TempDir()
	setupPatchFixtures(t, root)
	event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": repeatedUpdatePatch})
	files, err := event.Prepare(root)
	want := []File{
		{Path: "keep.txt", Before: new("section\r\none\nunchanged\rend"), After: new("section\r\nsecond edit\r\nunchanged\rend\r\n")},
		{Path: "old-name.txt", Before: new("old\n"), After: new("changed\n")},
	}
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("repeated update preview = %+v, %v", files, err)
	}
	for _, entry := range files {
		assertFile(t, root, entry.Path, entry.Before)
	}
}

func TestRepeatedUpdatesKeepPreviewLimitsAndRejectStaleContext(t *testing.T) {
	root := t.TempDir()
	setupPatchFixtures(t, root)
	for _, patch := range []string{
		strings.Replace(repeatedUpdatePatch, "-first edit", "-one", 1),
		"*** Begin Patch\n" + strings.Repeat("*** Update File: keep.txt\n@@\n+tail\n", maxFiles+1) + "*** End Patch",
		strings.Replace(repeatedUpdatePatch, "*** End Patch", "*** Delete File: keep.txt\n*** End Patch", 1),
	} {
		files, err := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": patch}).Prepare(root)
		if err == nil || files != nil {
			t.Fatalf("invalid repeated update returned %d files, %v", len(files), err)
		}
	}
	assertFile(t, root, "keep.txt", new("section\r\none\nunchanged\rend"))
}

// Codex keeps the file's own text for context lines found by its lenient
// matcher (codex-rs/apply-patch file_update.rs), so these expectations keep
// trailing spaces, indentation, and typographic punctuation from the baseline.
const fuzzyBaseline = "alpha  \n  beta\n\u201cgamma\u201d\ndelta\u2014x\nend"

var fuzzyPatches = []struct {
	name, hunk, want string
}{
	{"trailing whitespace", "@@\n alpha\n-  beta\n+  BETA", "alpha  \n  BETA\n\u201cgamma\u201d\ndelta\u2014x\nend\n"},
	{"surrounding whitespace", "@@\n beta\n+inserted", "alpha  \n  beta\ninserted\n\u201cgamma\u201d\ndelta\u2014x\nend\n"},
	{"punctuation context", "@@\n \"gamma\"\n+after", "alpha  \n  beta\n\u201cgamma\u201d\nafter\ndelta\u2014x\nend\n"},
	{"punctuation anchor and removal", "@@ \"gamma\"\n-delta-x\n+delta", "alpha  \n  beta\n\u201cgamma\u201d\ndelta\nend\n"},
	{"end of file", "@@\n-end  \n+END\n*** End of File", "alpha  \n  beta\n\u201cgamma\u201d\ndelta\u2014x\nEND\n"},
}

func fuzzyPatch(hunk string) string {
	return "*** Begin Patch\n*** Update File: fuzzy.txt\n" + hunk + "\n*** End Patch"
}

func TestCodexLenientMatchesKeepFileContext(t *testing.T) {
	for _, tc := range fuzzyPatches {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBaseline(t, root, "fuzzy.txt", fuzzyBaseline)
			files, err := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": fuzzyPatch(tc.hunk)}).Prepare(root)
			want := []File{{Path: "fuzzy.txt", Before: new(fuzzyBaseline), After: new(tc.want)}}
			if err != nil || !reflect.DeepEqual(files, want) {
				t.Fatalf("preview = %+v, %v", files, err)
			}
		})
	}
}

func TestCodexPatchMatchesNativeHelper(t *testing.T) {
	binary := os.Getenv("REVIEWHATCH_TEST_CODEX")
	if !filepath.IsAbs(binary) {
		t.Skip("set REVIEWHATCH_TEST_CODEX to the native Codex binary's absolute path")
	}
	for _, tc := range fuzzyPatches {
		root := t.TempDir()
		writeBaseline(t, root, "fuzzy.txt", fuzzyBaseline)
		cmd := exec.Command(binary, "--codex-run-as-apply-patch", fuzzyPatch(tc.hunk))
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("native %s patch failed: %s (%v)", tc.name, output, err)
		}
		assertFile(t, root, "fuzzy.txt", new(tc.want))
	}
	for _, patch := range []string{samplePatch, repeatedUpdatePatch, `*** Begin Patch
*** Update File: keep.txt
@@ section
-one
+two
@@
+new tail
*** Add File: empty.txt
*** End Patch`, `*** Begin Patch
*** Update File: keep.txt
@@
-  end
+replacement
*** End of File
*** End Patch`} {
		root := t.TempDir()
		setupPatchFixtures(t, root)
		files, err := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": patch}).Prepare(root)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "--codex-run-as-apply-patch", patch)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("native fixture patch failed: %s (%v)", output, err)
		}
		for _, file := range files {
			assertFile(t, root, file.Path, file.After)
		}
	}
}

func TestPreviewRejectsEscapesAndAmbiguousOperations(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeBaseline(t, outside, "outside.txt", "private")
	writeBaseline(t, root, "valid-source", "content\n")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, "outside.txt"), filepath.Join(root, "hardlink.txt")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../outside.txt", "link/outside.txt", "hardlink.txt", ".git/config",
		"subdir/.env.local", ".npmrc", ".ssh/config", filepath.Join(outside, "outside.txt")} {
		event := previewEvent(t, Claude, "Write", root, map[string]any{"file_path": path, "content": "replacement"})
		if files, err := event.Prepare(root); err == nil || files != nil {
			t.Errorf("unexpected preview for protected path %q: %+v, %v", path, files, err)
		}
	}
	for _, body := range []string{
		"*** Begin Patch\n*** Add File: ok\n+safe\n *** Add File: ../oops\n+x\n*** End Patch",
		"*** Begin Patch\n*** Add File: parent\n+x\n*** Add File: parent/new\n+y\n*** End Patch",
		"*** Begin Patch\n*** Add File: duplicate\n+x\n*** Add File: Duplicate\n+y\n*** End Patch",
		"*** Begin Patch\n*** Add File: valid\n+x\n*** End Patch\n*** Add File: hidden\n+y\n*** End Patch",
		"*** Begin Patch\n*** Delete File: link/outside.txt\n*** End Patch",
		"*** Begin Patch\n*** Environment ID: remote\n*** Add File: valid\n+x\n*** End Patch",
		"*** Begin Patch\n*** Update File: valid-source\n*** Move to: no-edits\n*** End Patch",
	} {
		event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": body})
		if files, err := event.Prepare(root); err == nil || files != nil {
			t.Errorf("unsupported patch produced preview: %+v, %v", files, err)
		}
	}
	assertFile(t, outside, "outside.txt", new("private"))
}

func TestPatchRejectsOneFileNamedTwoWays(t *testing.T) {
	root := t.TempDir()
	const composed, decomposed, upper = "caf\u00e9.txt", "cafe\u0301.txt", "CAF\u00c9.txt"
	// A case-sensitive filesystem needs each spelling to exist before the
	// preview reaches the duplicate-path check.
	for _, name := range []string{composed, decomposed, upper} {
		writeBaseline(t, root, name, "one\n")
	}
	update := func(name, from, to string) string {
		return "*** Update File: " + name + "\n@@\n-" + from + "\n+" + to + "\n"
	}
	for _, body := range []string{
		update(composed, "one", "two") + update(decomposed, "one", "three"),
		update(composed, "one", "two") + update(upper, "one", "three"),
		"*** Add File: new\u00e9\n+x\n*** Add File: newe\u0301\n+y\n",
	} {
		event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": "*** Begin Patch\n" + body + "*** End Patch"})
		files, err := event.Prepare(root)
		if reason, ok := PreviewFailureReason(err); !ok || files != nil || reason != "patch targets a path more than once" {
			t.Errorf("duplicate target preview = %+v, %v", files, err)
		}
	}
	assertFile(t, root, composed, new("one\n"))
}

func TestPatchShowsReviewedContentMovedIntoAnIgnoredPath(t *testing.T) {
	root := t.TempDir()
	writeBaseline(t, root, "source.txt", "old\n")
	patch := "*** Begin Patch\n*** Update File: source.txt\n*** Move to: ignored.txt\n@@\n-old\n+new\n*** End Patch"
	event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": patch})
	files, omitted, err := event.PrepareFiltered(root, func(string) error { return nil }, func(path string) bool { return filepath.Base(path) == "ignored.txt" })
	want := []File{{Path: "source.txt", Before: new("old\n")}, {Path: "ignored.txt", After: new("new\n")}}
	if err != nil || omitted || !reflect.DeepEqual(files, want) {
		t.Fatalf("move into ignored path = %+v, omitted %t, error %v", files, omitted, err)
	}
}

func TestPatchNoteKeyBindsThePatchAndBaseline(t *testing.T) {
	root := t.TempDir()
	writeBaseline(t, root, "keep.txt", "header\nold\nfooter\n")
	patch := "*** Begin Patch\n*** Update File: keep.txt\n@@\n-old\n+new\n*** End Patch\n"
	fingerprint := func(command string) string {
		t.Helper()
		event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": command})
		files, err := event.Prepare(root)
		if err != nil {
			t.Fatal(err)
		}
		return event.PatchNoteKey("", files)
	}
	initial := fingerprint(patch)
	if len(initial) != 64 || fingerprint(strings.ReplaceAll(strings.TrimSuffix(patch, "\n"), "\n", "\r\n")) != initial {
		t.Fatal("canonical copies of an exact patch must match")
	}
	if fingerprint(strings.Replace(patch, "@@\n", "@@\n header\n", 1)) == initial {
		t.Fatal("a different patch with the same resulting file must have a different key")
	}
	writeBaseline(t, root, "keep.txt", "another line\nheader\nold\nfooter\n")
	if fingerprint(patch) == initial {
		t.Fatal("notes must not follow a patch onto a shifted baseline")
	}
}

func previewEvent(t *testing.T, host Host, tool, root string, args map[string]any) Event {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return Event{Host: host, Name: PreToolUse, ToolName: tool, CWD: root, ToolInput: input}
}

func setupPatchFixtures(t *testing.T, root string) {
	t.Helper()
	writeBaseline(t, root, "keep.txt", "section\r\none\nunchanged\rend")
	writeBaseline(t, root, "delete.txt", "remove\n")
	writeBaseline(t, root, "old-name.txt", "old\n")
}

func writeBaseline(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, root, name string, want *string) {
	t.Helper()
	actual, err := os.ReadFile(filepath.Join(root, name))
	if want == nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should be absent, got %q, %v", name, actual, err)
		}
		return
	}
	if err != nil || string(actual) != *want {
		t.Fatalf("%s got %q, %v; want %q", name, actual, err, *want)
	}
}

func TestPatchReportsRemovalOmittedWhenMovingOutOfAnIgnoredPath(t *testing.T) {
	root := t.TempDir()
	writeBaseline(t, root, "ignored.txt", "old\n")
	patch := "*** Begin Patch\n*** Update File: ignored.txt\n*** Move to: reviewed.txt\n@@\n-old\n+new\n*** End Patch"
	event := previewEvent(t, Codex, "apply_patch", root, map[string]any{"command": patch})
	files, omitted, err := event.PrepareFiltered(root, func(string) error { return nil }, func(path string) bool { return filepath.Base(path) == "ignored.txt" })
	want := []File{{Path: "reviewed.txt", After: new("new\n")}}
	if err != nil || !omitted || !reflect.DeepEqual(files, want) {
		t.Fatalf("move out of ignored path = %+v, omitted %t, error %v", files, omitted, err)
	}
}
