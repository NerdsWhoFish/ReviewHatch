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
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const toolOutputLimit = 2 << 20

var toolSlots = make(chan struct{}, 4)

// Tool setup errors use fixed operator-facing text without local paths.
type toolSetupError string

func (e toolSetupError) Error() string { return string(e) }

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
}

func isolatedCommand(ctx context.Context, source, cwd string, command, runtimePaths []string, caches goCaches) (*exec.Cmd, func(), error) {
	select {
	case toolSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	cmd, cleanup, err := newIsolatedCommand(ctx, source, cwd, command, runtimePaths, caches)
	if err != nil {
		<-toolSlots
		return nil, nil, err
	}
	return cmd, func() {
		cleanup()
		<-toolSlots
	}, nil
}

// newIsolatedCommand grants read access to the frozen tree and named runtimes.
// Writable storage and HOME belong to this invocation alone.
func newIsolatedCommand(ctx context.Context, source, cwd string, command, runtimePaths []string, caches goCaches) (*exec.Cmd, func(), error) {
	executable, err := filepath.EvalSymlinks(command[0])
	if err != nil {
		return nil, nil, toolSetupError("The configured executable is unavailable. Check the command setting on the broker host.")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, errors.New("cannot determine the host home directory")
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, nil, errors.New("cannot resolve the host home directory")
	}
	scratch, err := os.MkdirTemp("", "reviewhatch-tool-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(scratch) }
	resolvedScratch, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	scratch = resolvedScratch
	readable := []string{source, scratch, executable, command[0]}
	bins := []string{"/usr/bin", "/bin"}
	for _, configured := range runtimePaths {
		resolved, err := filepath.EvalSymlinks(configured)
		if err != nil {
			cleanup()
			return nil, nil, toolSetupError("A configured runtime path is unavailable. Check runtimePaths on the broker host.")
		}
		if broadRuntime(configured, home) || broadRuntime(resolved, home) {
			cleanup()
			return nil, nil, toolSetupError("A configured runtime path is too broad. Use a specific tool path in runtimePaths.")
		}
		readable = append(readable, configured, resolved)
		if info, err := os.Stat(resolved); err == nil && info.IsDir() {
			bins = append(bins, resolved)
		} else {
			bins = append(bins, filepath.Dir(resolved))
		}
	}
	var moduleCache string
	if caches.modules != "" {
		moduleCache, err = filepath.EvalSymlinks(caches.modules)
		if err != nil {
			cleanup()
			return nil, nil, toolSetupError("The configured Go module cache is unavailable. Check goModuleCache on the broker host.")
		}
		info, statErr := os.Stat(moduleCache)
		if statErr != nil || !info.IsDir() || broadRuntime(caches.modules, home) || broadRuntime(moduleCache, home) {
			cleanup()
			return nil, nil, toolSetupError("The configured Go module cache must be a specific directory. Check goModuleCache.")
		}
		readable = append(readable, caches.modules, moduleCache)
	}

	buildEnv, buildPaths, err := sandboxGoBuildCache(caches.build, home, scratch)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if caches.build != "" {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.lint.go_build_cache.enabled", len(buildEnv) != 0))
	}
	readable = append(readable, buildPaths...)

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = darwinCommand(ctx, readable, scratch, executable, command[1:])
	case "linux":
		cmd, err = linuxCommand(ctx, readable, scratch, cwd, executable, command[1:])
	default:
		err = toolSetupError("This platform has no supported tool sandbox.")
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	cmd.Env = []string{
		"HOME=" + scratch,
		"TMPDIR=" + scratch,
		"TMP=" + scratch,
		"TEMP=" + scratch,
		"XDG_CACHE_HOME=" + scratch,
		"PATH=" + strings.Join(bins, string(os.PathListSeparator)),
		"LANG=C",
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"GOSUMDB=off",
	}
	if moduleCache != "" {
		cmd.Env = append(cmd.Env, "GOMODCACHE="+moduleCache)
	}
	cmd.Env = append(cmd.Env, buildEnv...)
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
	return cmd, cleanup, nil
}

func broadRuntime(directory, home string) bool {
	if beneath(directory, home) {
		return true
	}
	switch directory {
	case "/", "/opt", "/opt/homebrew", "/opt/homebrew/Cellar", "/opt/homebrew/opt",
		"/usr", "/usr/local", "/tmp", "/var", "/private", "/private/tmp", "/private/var",
		"/home", "/Users", "/root", "/etc", "/private/etc", "/run", "/var/run", "/private/var/run":
		return true
	default:
		return false
	}
}

func darwinCommand(ctx context.Context, readable []string, scratch, executable string, arguments []string) *exec.Cmd {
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
	fmt.Fprintf(&policy, "(allow file-write* (subpath %s))\n", strconv.Quote(scratch))
	args := append([]string{"-p", policy.String(), executable}, arguments...)
	return exec.CommandContext(ctx, "/usr/bin/sandbox-exec", args...)
}

func linuxCommand(ctx context.Context, readable []string, scratch, cwd, executable string, arguments []string) (*exec.Cmd, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, toolSetupError("Bubblewrap is required for isolated tools on Linux. Check that it is installed and on the broker's PATH.")
	}
	args := []string{"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
	readable = append([]string{"/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share", "/bin", "/lib", "/lib64", "/etc/ld.so.cache"}, readable...)
	mounted := make(map[string]bool)
	for _, name := range readable {
		if _, err := os.Stat(name); err == nil && !mounted[name] {
			args = append(args, "--ro-bind", name, name)
			mounted[name] = true
		}
	}
	args = append(args, "--bind", scratch, scratch, "--chdir", cwd, "--", executable)
	return exec.CommandContext(ctx, bwrap, append(args, arguments...)...), nil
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
