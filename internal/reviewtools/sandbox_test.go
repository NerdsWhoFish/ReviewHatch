package reviewtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// runSandboxed returns stdout. macOS sh reports its denied shell selector on stderr.
func runSandboxed(t *testing.T, command ...string) (string, error) {
	t.Helper()
	needToolSandbox(t)
	source := filepath.Join(resolvedTempDir(t), "snapshot", "after")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	cmd, cleanup, err := newIsolatedCommand(t.Context(), source, source, command, nil, goCaches{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, stderr.String())
	}
	return stdout.String(), nil
}

func TestSandboxDeniesNetwork(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port
	out, err := runSandboxed(t, "/bin/bash", "-c", fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d && echo connected", port))
	if err == nil || strings.Contains(out, "connected") {
		t.Fatalf("a sandboxed tool reached the network: %q (%v)", out, err)
	}
}

func TestSandboxConfinesWritesToScratch(t *testing.T) {
	outside := filepath.Join(resolvedTempDir(t), "leaked")
	out, err := runSandboxed(t, "/bin/sh", "-c", fmt.Sprintf(`echo leaked > '%s'; echo kept > "$TMPDIR/kept" && cat "$TMPDIR/kept"`, outside))
	if err != nil || strings.TrimSpace(out) != "kept" {
		t.Fatalf("scratch was not writable: %q (%v)", out, err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a sandboxed tool wrote outside its scratch directory")
	}
}

func TestSandboxDeniesReadsOutsideGrants(t *testing.T) {
	secret := filepath.Join(resolvedTempDir(t), "secret.txt")
	writeFixture(t, filepath.Dir(secret), "secret.txt", "do not read\n")
	out, err := runSandboxed(t, "/bin/cat", secret)
	if err == nil || strings.Contains(out, "do not read") {
		t.Fatalf("a sandboxed tool read an ungranted file: %q (%v)", out, err)
	}
}

func TestSandboxAppliesResourceLimits(t *testing.T) {
	out, err := runSandboxed(t, "/bin/sh", "-c", "ulimit -c; ulimit -f")
	if got := strings.Fields(out); err != nil || len(got) != 2 || got[0] != "0" || got[1] != fmt.Sprint(toolFileSizeBlocks) {
		t.Fatalf("tool limits: %q (%v)", out, err)
	}
}

func TestToolSlotWaitHasItsOwnLimit(t *testing.T) {
	previous := toolSlotWait
	toolSlotWait = 20 * time.Millisecond
	t.Cleanup(func() { toolSlotWait = previous })
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for range cap(toolSlots) {
		release, err := acquireToolSlot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	_, err := acquireToolSlot(t.Context())
	var kind interface{ CheckFailureKind() string }
	if !errors.As(CheckFailure("vet", err), &kind) || kind.CheckFailureKind() != "tool_slot" {
		t.Fatalf("a full queue was not reported as a slot wait: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := acquireToolSlot(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled request was reported as a slot wait: %v", err)
	}
}

func TestBroadRuntimeRejectsSensitiveAndSharedPaths(t *testing.T) {
	base := resolvedTempDir(t)
	home := filepath.Join(base, "home")
	temporary, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{home, true},
		{base, true},
		{filepath.Join(home, ".ssh", "keys"), true},
		{filepath.Join(home, ".config", "gh"), true},
		{filepath.Join(home, "Library"), true},
		{filepath.Join(home, "Library", "Caches"), true},
		{filepath.Join(home, "Library", "Keychains"), true},
		{filepath.Join(home, ".local", "share", "keyrings"), true},
		{filepath.Join(home, "Library", "Caches", "go-build"), false},
		{filepath.Join(home, ".local", "share", "mise", "go"), false},
		{filepath.Join(home, "projects", "tool", "bin"), false},
		{"/Users/someone-else/tools", true},
		{"/home/someone-else/tools", true},
		{"/Volumes", true},
		{"/Volumes/Disk", true},
		{"/Volumes/Disk/toolchain", false},
		{"/private/var/folders/zz/other/T/tool", true},
		{filepath.Join(temporary, "reviewhatch-tool-1"), true},
		{filepath.Join(temporary, "toolchain"), false},
		{"/opt", true},
		{"/opt/tools/.git/hooks", true},
		{"/opt/tools/.env", true},
		{"/opt/homebrew/opt/markdownlint-cli2/libexec/lib/node_modules/markdownlint-cli2", false},
	} {
		if got := broadRuntime(tc.path, home); got != tc.want {
			t.Errorf("broadRuntime(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
}

func TestRuntimePathsCannotReachOtherSnapshots(t *testing.T) {
	base := resolvedTempDir(t)
	storage := filepath.Join(base, "snapshots")
	home := filepath.Join(base, "home")
	for _, tc := range []struct {
		path string
		want bool
	}{
		{filepath.Join(storage, "other-review", "after"), true},
		{base, true},
		{filepath.Join(base, "tools"), false},
	} {
		if got := unsafeRuntime(tc.path, tc.path, home, storage); got != tc.want {
			t.Errorf("unsafeRuntime(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
}
