// Package gittest runs Git for tests without the developer's configuration,
// hooks, signing keys, or ignore files.
package gittest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The developer's global hooks, templates, signing, and excludes otherwise
// leak into fixtures and into the Git commands production code runs.
var isolatedEnv = map[string]string{
	"GIT_CONFIG_GLOBAL":   "/dev/null",
	"GIT_CONFIG_NOSYSTEM": "1",
	"XDG_CONFIG_HOME":     "/dev/null",
	"GIT_TERMINAL_PROMPT": "0",
	"GIT_AUTHOR_NAME":     "Fixture",
	"GIT_AUTHOR_EMAIL":    "fixture@example.test",
	"GIT_COMMITTER_NAME":  "Fixture",
	"GIT_COMMITTER_EMAIL": "fixture@example.test",
}

var fixtureOptions = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "commit.gpgSign=false",
	"-c", "tag.gpgSign=false",
	"-c", "init.defaultBranch=main",
	"-c", "protocol.file.allow=always",
}

// Main isolates every Git process the test binary starts, then runs the tests.
func Main(m *testing.M) int {
	for name, value := range isolatedEnv {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	return m.Run()
}

// Command prepares an isolated Git command in a directory.
func Command(t testing.TB, directory string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append(slices.Clone(fixtureOptions), args...)...)
	cmd.Dir = directory
	cmd.Env = environment()
	return cmd
}

// Run runs isolated Git in a directory and fails the test on error.
func Run(t testing.TB, directory string, args ...string) string {
	t.Helper()
	out, err := Command(t, directory, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func environment() []string {
	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := isolatedEnv[name]; replaced || strings.HasPrefix(name, "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	for name, value := range isolatedEnv {
		env = append(env, name+"="+value)
	}
	return env
}
