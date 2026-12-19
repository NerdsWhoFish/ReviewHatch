package reviewtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const toolOutputLimit = 2 << 20

var toolSlots = make(chan struct{}, 4)

// toolSlotWait bounds the queue separately from each tool's own timeout.
var toolSlotWait = 2 * time.Minute

// toolFileSizeBlocks caps each file a tool writes at 1 GiB, in the 512-byte
// blocks that POSIX sh uses for ulimit -f.
const toolFileSizeBlocks = 1 << 21

// Tool setup errors use fixed operator-facing text without local paths.
type toolSetupError string

func (e toolSetupError) Error() string { return string(e) }

type toolSlotError struct{}

func (toolSlotError) Error() string { return "timed out waiting for a free tool slot" }

func (toolSlotError) CheckFailureKind() string { return "tool_slot" }

func (toolSlotError) CheckMessage() string {
	return "Required checks timed out waiting for a free tool slot. Other checks are using every slot; retry when they finish."
}

func boundedContext(ctx context.Context, seconds int) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, toolTimeout(seconds))
}

func toolTimeout(seconds int) time.Duration {
	if seconds == 0 {
		seconds = 20
	}
	return time.Duration(seconds) * time.Second
}

type goCaches struct {
	modules string
	build   string
	// project is a persistent per-project cache directory, or "" for scratch.
	project  string
	trimpath bool
}

// acquireToolSlot waits for a shared tool slot under its own limit, so a busy
// broker is not reported as a slow tool.
func acquireToolSlot(ctx context.Context) (func(), error) {
	started := time.Now()
	wait, cancel := context.WithTimeout(ctx, toolSlotWait)
	defer cancel()
	var err error
	select {
	case toolSlots <- struct{}{}:
		if err = wait.Err(); err != nil {
			<-toolSlots
			if ctx.Err() == nil {
				err = toolSlotError{}
			}
		}
	case <-wait.Done():
		err = ctx.Err()
		if err == nil {
			err = toolSlotError{}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int64("reviewhatch.tool.slot_wait_ms", time.Since(started).Milliseconds()),
		attribute.Bool("reviewhatch.tool.slot_acquired", err == nil),
	)
	if err != nil {
		return nil, err
	}
	return func() { <-toolSlots }, nil
}

// sandboxGrants are the read-only paths, executable directories, and Go cache
// settings a tool receives.
type sandboxGrants struct {
	readable     []string
	writable     []string
	bins         []string
	moduleCache  string
	projectCache string
	buildEnv     []string
}

// newIsolatedCommand grants read access to the frozen tree and named runtimes.
// Writable storage and HOME belong to this invocation alone.
func newIsolatedCommand(ctx context.Context, source, cwd string, command, runtimePaths []string, caches goCaches) (*exec.Cmd, func(), error) {
	executable, err := filepath.EvalSymlinks(command[0])
	if err != nil {
		return nil, nil, toolSetupError("The configured executable is unavailable. Check the command setting on the broker host.")
	}
	home, err := resolvedHome()
	if err != nil {
		return nil, nil, err
	}
	scratch, removeScratch, err := newScratch()
	if err != nil {
		return nil, nil, err
	}
	grants, err := newSandboxGrants(ctx, source, scratch, home, runtimePaths, caches)
	if err != nil {
		removeScratch()
		return nil, nil, err
	}
	grants.readable = append(grants.readable, executable, command[0])
	cmd, err := sandboxedCommand(ctx, grants.readable, grants.writable, cwd, executable, command[1:])
	if err != nil {
		removeScratch()
		return nil, nil, err
	}
	cmd.Env = toolEnvironment(scratch, grants)
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	return cmd, removeScratch, nil
}

func resolvedHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("cannot determine the host home directory")
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", errors.New("cannot resolve the host home directory")
	}
	return home, nil
}

func newScratch() (string, func(), error) {
	scratch, err := os.MkdirTemp("", "reviewhatch-tool-*")
	if err != nil {
		return "", nil, err
	}
	remove := func() { _ = os.RemoveAll(scratch) }
	resolved, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		remove()
		return "", nil, err
	}
	return resolved, remove, nil
}

func newSandboxGrants(ctx context.Context, source, scratch, home string, runtimePaths []string, caches goCaches) (sandboxGrants, error) {
	grants := sandboxGrants{readable: []string{source, scratch}, writable: []string{scratch}, bins: []string{"/usr/bin", "/bin"}}
	if caches.project != "" {
		grants.readable = append(grants.readable, caches.project)
		grants.writable = append(grants.writable, caches.project)
		grants.projectCache = caches.project
	}
	// Snapshots of other reviews are siblings of this one.
	storage := filepath.Dir(filepath.Dir(source))
	for _, configured := range runtimePaths {
		resolved, err := filepath.EvalSymlinks(configured)
		if err != nil {
			return grants, toolSetupError("A configured runtime path is unavailable. Check runtimePaths on the broker host.")
		}
		if unsafeRuntime(configured, resolved, home, storage) {
			return grants, toolSetupError("A configured runtime path is too broad or sensitive. Use a specific tool path in runtimePaths.")
		}
		grants.readable = append(grants.readable, configured, resolved)
		if info, err := os.Stat(resolved); err == nil && info.IsDir() {
			grants.bins = append(grants.bins, resolved)
		} else {
			grants.bins = append(grants.bins, filepath.Dir(resolved))
		}
	}
	if caches.modules != "" {
		moduleCache, err := filepath.EvalSymlinks(caches.modules)
		if err != nil {
			return grants, toolSetupError("The configured Go module cache is unavailable. Check goModuleCache on the broker host.")
		}
		info, statErr := os.Stat(moduleCache)
		if statErr != nil || !info.IsDir() || unsafeRuntime(caches.modules, moduleCache, home, storage) {
			return grants, toolSetupError("The configured Go module cache must be a specific directory. Check goModuleCache.")
		}
		grants.readable = append(grants.readable, caches.modules, moduleCache)
		grants.moduleCache = moduleCache
	}
	buildEnv, buildPaths, err := sandboxGoBuildCache(caches, home, storage, scratch)
	if err != nil {
		return grants, err
	}
	if caches.build != "" {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.lint.go_build_cache.enabled", len(buildEnv) != 0))
	}
	grants.readable = append(grants.readable, buildPaths...)
	grants.buildEnv = buildEnv
	return grants, nil
}

func unsafeRuntime(configured, resolved, home, storage string) bool {
	for _, name := range []string{configured, resolved} {
		if broadRuntime(name, home) || beneath(name, storage) || beneath(storage, name) {
			return true
		}
	}
	return false
}

func toolEnvironment(scratch string, grants sandboxGrants) []string {
	env := []string{
		"HOME=" + scratch,
		"TMPDIR=" + scratch,
		"TMP=" + scratch,
		"TEMP=" + scratch,
		"XDG_CACHE_HOME=" + scratch,
		"PATH=" + strings.Join(grants.bins, string(os.PathListSeparator)),
		"LANG=C",
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"GOSUMDB=off",
	}
	if grants.moduleCache != "" {
		env = append(env, "GOMODCACHE="+grants.moduleCache)
	}
	if grants.projectCache != "" {
		// golangci-lint ignores XDG_CACHE_HOME on macOS.
		env = append(env, "GOLANGCI_LINT_CACHE="+filepath.Join(grants.projectCache, "golangci-lint"),
			"GOPLSCACHE="+filepath.Join(grants.projectCache, "gopls"))
	}
	return append(env, grants.buildEnv...)
}

var systemRoots = []string{
	"/", "/opt", "/opt/homebrew", "/opt/homebrew/Cellar", "/opt/homebrew/opt",
	"/usr", "/usr/local", "/tmp", "/var", "/private", "/private/tmp", "/private/var",
	"/home", "/Users", "/root", "/etc", "/private/etc", "/run", "/var/run", "/private/var/run",
	"/Volumes", "/Library", "/System", "/Applications", "/var/tmp", "/private/var/tmp",
}

// Other users' homes. The operator's own home is checked separately.
var userRoots = []string{"/Users", "/home", "/root", "/var/root", "/private/var/root"}

// Credential and personal data directories under the operator's home.
var sensitiveHome = []string{
	".ssh", ".aws", ".gnupg", ".config", ".kube", ".docker", ".azure", ".netrc", ".npmrc",
	".git-credentials", ".password-store", ".terraform.d", ".codex", ".claude", ".claude.json",
	".local/share/keyrings", "library",
}

// Tool caches under ~/Library are accepted one directory below these.
var libraryCaches = []string{"library/caches", "library/developer"}

// broadRuntime rejects read grants that would expose a whole home, another
// user, credentials, removable volumes, or other reviews' snapshots and
// scratch directories.
func broadRuntime(directory, home string) bool {
	if beneath(directory, home) || slices.Contains(systemRoots, directory) || reviewpath.Sensitive(directory) {
		return true
	}
	if beneath(home, directory) {
		return sensitiveHomePath(directory, home)
	}
	for _, users := range userRoots {
		if beneath(users, directory) {
			return true
		}
	}
	if relative, err := filepath.Rel("/Volumes", directory); err == nil && filepath.IsLocal(relative) && !strings.Contains(relative, "/") {
		return true
	}
	return reviewTemporary(directory)
}

func sensitiveHomePath(directory, home string) bool {
	relative, err := filepath.Rel(home, directory)
	if err != nil {
		return true
	}
	relative = strings.ToLower(filepath.ToSlash(relative))
	for _, cache := range libraryCaches {
		if rest, ok := strings.CutPrefix(relative, cache+"/"); ok && rest != "" {
			return false
		}
	}
	for _, sensitive := range sensitiveHome {
		if relative == sensitive || strings.HasPrefix(relative, sensitive+"/") {
			return true
		}
	}
	return false
}

// reviewTemporary covers the temporary roots that hold other tools' scratch
// space and temporary snapshots, and the per-user temporary areas of macOS.
func reviewTemporary(directory string) bool {
	temporary, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return true
	}
	for _, root := range []string{temporary, "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"} {
		if beneath(directory, root) {
			return true
		}
		relative, err := filepath.Rel(root, directory)
		if err == nil && filepath.IsLocal(relative) && strings.HasPrefix(strings.ToLower(relative), "reviewhatch-") {
			return true
		}
	}
	for _, folders := range []string{"/private/var/folders", "/var/folders"} {
		if beneath(folders, directory) && !beneath(temporary, directory) {
			return true
		}
	}
	return false
}

func sandboxedCommand(ctx context.Context, readable, writable []string, cwd, executable string, arguments []string) (*exec.Cmd, error) {
	var launcher []string
	var err error
	switch runtime.GOOS {
	case "darwin":
		launcher = darwinCommand(readable, writable, executable, arguments)
	case "linux":
		launcher, err = linuxCommand(readable, writable, cwd, executable, arguments)
	default:
		err = toolSetupError("This platform has no supported tool sandbox.")
	}
	if err != nil {
		return nil, err
	}
	return withToolLimits(ctx, launcher), nil
}

// Every descendant inherits these limits. RLIMIT_NPROC counts all of the user's
// processes and address-space limits break runtimes that reserve large ranges.
func withToolLimits(ctx context.Context, launcher []string) *exec.Cmd {
	script := fmt.Sprintf(`ulimit -c 0 && ulimit -f %d && exec "$@"`, toolFileSizeBlocks)
	return exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", script, "reviewhatch-tool"}, launcher...)...)
}

func darwinCommand(readable, writable []string, executable string, arguments []string) []string {
	paths := append(readable, "/System", "/Library/Apple", "/usr/lib", "/usr/share", "/usr/bin", "/bin", "/dev/random", "/dev/urandom")
	var policy strings.Builder
	policy.WriteString("(version 1)\n(deny default)\n(allow process-exec process-fork sysctl-read)\n")
	// dyld inspects the literal root when finding its shared cache.
	policy.WriteString("(allow signal (target self))\n(allow file-read* (literal \"/\"))\n")
	policy.WriteString("(allow file-read* file-write* (literal \"/dev/null\"))\n")
	for _, name := range paths {
		info, err := os.Stat(name)
		if err != nil {
			continue
		}
		filter := "literal"
		if info.IsDir() {
			filter = "subpath"
		}
		fmt.Fprintf(&policy, "(allow file-read* (%s %s))\n", filter, strconv.Quote(name))
		for parent := filepath.Dir(name); parent != "/"; parent = filepath.Dir(parent) {
			fmt.Fprintf(&policy, "(allow file-read-metadata (literal %s))\n", strconv.Quote(parent))
		}
	}
	for _, name := range writable {
		fmt.Fprintf(&policy, "(allow file-write* (subpath %s))\n", strconv.Quote(name))
	}
	return append([]string{"/usr/bin/sandbox-exec", "-p", policy.String(), executable}, arguments...)
}

// The new PID namespace from --unshare-all dies with Bubblewrap, so a tool that
// calls setsid cannot outlive the timeout kill.
func linuxCommand(readable, writable []string, cwd, executable string, arguments []string) ([]string, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, toolSetupError("Bubblewrap is required for isolated tools on Linux. Check that it is installed and on the broker's PATH.")
	}
	args := []string{bwrap, "--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
	readable = append([]string{"/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share", "/bin", "/lib", "/lib64", "/etc/ld.so.cache"}, readable...)
	mounted := make(map[string]bool)
	for _, name := range readable {
		if _, err := os.Stat(name); err == nil && !mounted[name] {
			args = append(args, "--ro-bind", name, name)
			mounted[name] = true
		}
	}
	for _, name := range writable {
		args = append(args, "--bind", name, name)
	}
	args = append(args, "--chdir", cwd, "--", executable)
	return append(args, arguments...), nil
}

type cappedOutput struct {
	data     bytes.Buffer
	overflow bool
}

func (b *cappedOutput) Write(data []byte) (int, error) {
	length := len(data)
	if free := toolOutputLimit - b.data.Len(); length > free {
		b.overflow = true
		data = data[:free]
	}
	_, _ = b.data.Write(data)
	return length, nil
}
