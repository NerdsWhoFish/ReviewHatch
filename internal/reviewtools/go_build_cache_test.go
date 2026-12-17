package reviewtools

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoBuildCacheReadsSeedAndKeepsWritesPrivate(t *testing.T) {
	seed, scratch := t.TempDir(), t.TempDir()
	t.Setenv(goBuildCacheSeed, seed)
	t.Setenv("GOCACHE", scratch)
	const seeded = "1111111111111111111111111111111111111111111111111111111111111111"
	const local = "2222222222222222222222222222222222222222222222222222222222222222"
	const linked = "3333333333333333333333333333333333333333333333333333333333333333"
	const seedOutput = "64ebd267717810f9524a58c6d7715bd9502b3c9235b291a7104389b372aeec4b"
	const localOutput = "ce59a877c98d548305dbcf07b6d61ecfe4ec595f8fcafef8b8947a3dd33ceab3"
	writeFixture(t, seed, "64/"+seedOutput+"-d", "compiled")
	writeFixture(t, seed, "11/"+seeded+"-a", "v1 "+seeded+" "+seedOutput+"                    8                    1\n")
	writeFixture(t, seed, "33/"+linked+"-a", "v1 "+linked+" "+localOutput+"                   12                    1\n")
	outside := filepath.Join(t.TempDir(), "artifact")
	writeFixture(t, filepath.Dir(outside), "artifact", "new artifact")
	if err := os.Mkdir(filepath.Join(seed, "ce"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(seed, "ce", localOutput+"-d")); err != nil {
		t.Fatal(err)
	}

	var input, output bytes.Buffer
	for index, request := range []struct{ command, action, artifact string }{
		{"get", seeded, ""},
		{"get", linked, ""},
		{"get", local, ""},
		{"put", local, "new artifact"},
		{"get", local, ""},
		{"close", "", ""},
	} {
		id, _ := hex.DecodeString(request.action)
		result, _ := hex.DecodeString(localOutput)
		if err := json.NewEncoder(&input).Encode(cacheRequest{
			ID: int64(index + 1), Command: request.command, ActionID: id,
			OutputID: result, BodySize: int64(len(request.artifact)),
		}); err != nil {
			t.Fatal(err)
		}
		if request.artifact != "" {
			fmt.Fprintf(&input, "\n%q\n", base64.StdEncoding.EncodeToString([]byte(request.artifact)))
		}
	}
	if err := RunGoBuildCache(&input, &output); err != nil {
		t.Fatal(err)
	}
	var replies []cacheResponse
	decoder := json.NewDecoder(&output)
	for decoder.More() {
		var reply cacheResponse
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		replies = append(replies, reply)
	}
	if len(replies) != 7 {
		t.Fatalf("expected capabilities and six replies, got %d", len(replies))
	}
	if replies[1].Miss || replies[1].DiskPath != filepath.Join(seed, "64", seedOutput+"-d") || replies[1].Size != 8 {
		t.Fatalf("expected a direct seed hit: %+v", replies[1])
	}
	if replies[1].Time == nil || replies[1].Time.UnixNano() != 1 {
		t.Fatalf("seed hit lost its original cache timestamp: %+v", replies[1])
	}
	if !replies[2].Miss || !replies[3].Miss {
		t.Fatalf("expected misses for the symlink and the new cache key: %+v", replies[2:4])
	}
	expected := filepath.Join(scratch, "ce", localOutput+"-d")
	if replies[4].DiskPath != expected || replies[5].DiskPath != expected || replies[5].Miss {
		t.Fatalf("expected a private cache hit: %+v", replies[4:6])
	}
	if body, err := os.ReadFile(expected); err != nil || string(body) != "new artifact" {
		t.Fatalf("incorrect private cache body %q: %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(seed, "22", local+"-a")); !os.IsNotExist(err) {
		t.Fatalf("put changed the seed: %v", err)
	}
}

func TestGoBuildCacheSeedIsReadOnlyInLint(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	seed := t.TempDir()
	writeFixture(t, seed, "README", goCacheReadme)
	writeFixture(t, seed, "fixture", "trusted")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", After: new("package main\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	const check = `
		set -eu
		test -n "$GOCACHEPROG"
		test "$(cat "$REVIEWHATCH_GO_BUILD_CACHE_SEED/fixture")" = trusted
		if (printf changed >"$REVIEWHATCH_GO_BUILD_CACHE_SEED/fixture") 2>/dev/null; then exit 9; fi
		printf scratch >"$GOCACHE/fixture"
	`
	profile := LintProfile{
		Name: "go-cache", Files: []string{"**/*.go"}, Scope: "file", Format: "paths",
		Command: []string{"/bin/sh", "-c", check}, GoBuildCache: seed,
	}
	if _, err := Lint(t.Context(), snapshot, []LintProfile{profile}); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(seed, "fixture")); err != nil || strings.TrimSpace(string(body)) != "trusted" {
		t.Fatalf("lint modified the seed: %q, %v", body, err)
	}
}

func TestGoBuildCacheSeedIsReadOnlyInLanguageServer(t *testing.T) {
	needToolSandbox(t)
	snapshot := fixtureSnapshot(t)
	seed := t.TempDir()
	writeFixture(t, seed, "README", goCacheReadme)
	writeFixture(t, seed, "fixture", "trusted")
	navigator := fixtureNavigator(t, "lsp-fixture-cache", 20)
	profiles := append([]LSPProfile(nil), navigator.profiles...)
	profiles[0].GoBuildCache = seed
	_, err := navigator.NavigateProject(t.Context(), snapshot, NavigationRequest{Path: "main.go", Side: "after", Action: "capabilities"}, "", profiles)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(filepath.Join(seed, "fixture")); err != nil || string(body) != "trusted" {
		t.Fatalf("language server modified the seed: %q, %v", body, err)
	}
}

func verifyLSPFixtureCache() bool {
	seed, scratch := os.Getenv(goBuildCacheSeed), os.Getenv("GOCACHE")
	if seed == "" || scratch == "" || os.Getenv("GOCACHEPROG") == "" {
		return false
	}
	fixture := filepath.Join(seed, "fixture")
	body, err := os.ReadFile(fixture)
	if err != nil || string(body) != "trusted" {
		return false
	}
	if err := os.WriteFile(fixture, []byte("changed"), 0600); err == nil {
		return false
	}
	return os.WriteFile(filepath.Join(scratch, "fixture"), []byte("scratch"), 0600) == nil
}
