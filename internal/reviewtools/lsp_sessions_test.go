package reviewtools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestLSPOutputHolderProcess starts a descendant that leaves the process
// group while holding stdout, then becomes the ordinary fixture server.
func TestLSPOutputHolderProcess(t *testing.T) {
	switch os.Args[len(os.Args)-1] {
	case "lsp-output-holder":
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "lsp-fixture-orphan":
		holder := exec.Command(os.Args[0], "-test.run=^TestLSPOutputHolderProcess$", "--", "lsp-output-holder")
		holder.Stdout = os.Stdout
		holder.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := holder.Start(); err != nil {
			os.Exit(6)
		}
		server := []string{os.Args[0], "-test.run=^TestLSPFixtureProcess$", "--", "lsp-fixture-go"}
		_ = syscall.Exec(os.Args[0], server, os.Environ())
		os.Exit(7)
	}
}

func fixtureNavigator(t *testing.T, variant string, timeout int) *Navigator {
	t.Helper()
	needToolSandbox(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	entry := "TestLSPFixtureProcess"
	if variant == "lsp-fixture-orphan" {
		entry = "TestLSPOutputHolderProcess"
	}
	navigator := NewNavigator([]LSPProfile{{
		Name: "fixture", Files: []string{"**/*.go"}, LanguageID: "go", TimeoutSeconds: timeout,
		Command: []string{executable, "-test.run=^" + entry + "$", "--", variant},
	}})
	t.Cleanup(navigator.Close)
	return navigator
}

func fixtureSnapshot(t *testing.T) *Snapshot {
	t.Helper()
	root := t.TempDir()
	before, after := "first\nsecond\n", "first\nchanged\n"
	writeFixture(t, root, "main.go", before)
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", Before: &before, After: &after}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	return snapshot
}

// The slow fixture delays hover on the second line by 1.5 seconds.
func fixtureHover(ctx context.Context, navigator *Navigator, snapshot *Snapshot, side string, line int) (string, error) {
	result, err := navigator.Navigate(ctx, snapshot, NavigationRequest{Path: "main.go", Side: side, Action: "hover", Line: line, Column: 1})
	if err != nil {
		return "", err
	}
	var hover struct{ Instance string }
	if err := json.Unmarshal(result.Result, &hover); err != nil || hover.Instance == "" {
		return "", errors.New("invalid fixture hover")
	}
	return hover.Instance, nil
}

func sessionTrees(navigator *Navigator) []string {
	navigator.mu.Lock()
	defer navigator.mu.Unlock()
	var trees []string
	for workspace := range navigator.sessions {
		trees = append(trees, workspace.tree)
	}
	slices.Sort(trees)
	return trees
}

func waitForBusySessions(t *testing.T, navigator *Navigator, count int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		navigator.mu.Lock()
		busy := 0
		for _, session := range navigator.sessions {
			if session.busy {
				busy++
			}
		}
		navigator.mu.Unlock()
		if busy == count {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d busy sessions", count)
}

func TestNavigatorWaitsForCapacityOutsideTheRequestDeadline(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-slow", 1)
	occupied, waiting := fixtureSnapshot(t), fixtureSnapshot(t)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(t.Context(), "navigation")

	slow := make(chan error, 2)
	for _, side := range []string{"before", "after"} {
		go func() {
			_, err := fixtureHover(t.Context(), navigator, occupied, side, 2)
			slow <- err
		}()
	}
	waitForBusySessions(t, navigator, 2)
	started := time.Now()
	if _, err := fixtureHover(ctx, navigator, waiting, "after", 1); err != nil {
		t.Fatalf("request that waited for capacity failed: %v", err)
	}
	if waited := time.Since(started); waited < time.Second {
		t.Fatalf("request did not wait for a session: %s", waited)
	}
	span.End()
	for range 2 {
		if err := <-slow; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow request = %v, want deadline", err)
		}
	}
	var phases []string
	for _, ended := range recorder.Ended() {
		phases = append(phases, ended.Name())
	}
	for _, phase := range []string{"review.navigation.wait", "review.lsp.start", "review.lsp.initialize", "review.lsp.request"} {
		if !slices.Contains(phases, phase) {
			t.Fatalf("missing %s span in %v", phase, phases)
		}
	}
}

func TestNavigatorReportsBusyCapacity(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-slow", 5)
	navigator.wait = 100 * time.Millisecond
	occupied, waiting := fixtureSnapshot(t), fixtureSnapshot(t)
	done := make(chan struct{}, 2)
	for _, side := range []string{"before", "after"} {
		go func() {
			_, _ = fixtureHover(t.Context(), navigator, occupied, side, 2)
			done <- struct{}{}
		}()
	}
	waitForBusySessions(t, navigator, 2)
	if _, err := fixtureHover(t.Context(), navigator, waiting, "after", 1); !errors.Is(err, ErrNavigationBusy) {
		t.Fatalf("hover without capacity = %v, want busy", err)
	}
	<-done
	<-done
}

func TestNavigatorKeepsServerAfterDeadlineOrAbandonment(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-slow", 1)
	snapshot := fixtureSnapshot(t)
	instance, err := fixtureHover(t.Context(), navigator, snapshot, "after", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixtureHover(t.Context(), navigator, snapshot, "after", 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow hover = %v, want deadline", err)
	}
	if same, err := fixtureHover(t.Context(), navigator, snapshot, "after", 1); err != nil || same != instance {
		t.Fatalf("server answering within the grace period was replaced: %v", err)
	}

	abandoned, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := fixtureHover(abandoned, navigator, snapshot, "after", 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("abandoned hover = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("abandoned hover waited %s", elapsed)
	}
	if same, err := fixtureHover(t.Context(), navigator, snapshot, "after", 1); err != nil || same != instance {
		t.Fatalf("abandoned request replaced the server: %v", err)
	}
}

func TestNavigatorEvictsOldestIdleSession(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-go", 5)
	first, second := fixtureSnapshot(t), fixtureSnapshot(t)
	for _, step := range []struct {
		snapshot *Snapshot
		side     string
	}{{first, "before"}, {first, "after"}, {second, "after"}} {
		if _, err := fixtureHover(t.Context(), navigator, step.snapshot, step.side, 1); err != nil {
			t.Fatal(err)
		}
	}
	kept, _ := first.tree("after")
	added, _ := second.tree("after")
	want := []string{kept, added}
	slices.Sort(want)
	if got := sessionTrees(navigator); !slices.Equal(got, want) {
		t.Fatalf("sessions after eviction = %v, want %v", got, want)
	}

	navigator.mu.Lock()
	navigator.idle = time.Millisecond
	navigator.mu.Unlock()
	if _, err := fixtureHover(t.Context(), navigator, second, "after", 1); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(sessionTrees(navigator), added) {
		if time.Now().After(deadline) {
			t.Fatal("idle session did not expire")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNavigatorCloseWhileBusy(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-slow", 10)
	snapshot := fixtureSnapshot(t)
	result := make(chan error, 1)
	go func() {
		_, err := fixtureHover(t.Context(), navigator, snapshot, "after", 2)
		result <- err
	}()
	waitForBusySessions(t, navigator, 1)
	closed := make(chan struct{})
	go func() {
		navigator.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while a request was busy")
	}
	if err := <-result; err == nil {
		t.Fatal("busy request succeeded after Close")
	}
	if trees := sessionTrees(navigator); len(trees) != 0 {
		t.Fatalf("sessions remain after Close: %v", trees)
	}
	if _, err := fixtureHover(t.Context(), navigator, snapshot, "after", 1); err == nil {
		t.Fatal("closed navigator accepted a request")
	}
}

func TestNavigatorStopsServerWhoseChildHoldsOutput(t *testing.T) {
	navigator := fixtureNavigator(t, "lsp-fixture-orphan", 5)
	first, second := fixtureSnapshot(t), fixtureSnapshot(t)
	for _, snapshot := range []*Snapshot{first, first, second} {
		side := "after"
		if snapshot == first && len(sessionTrees(navigator)) == 0 {
			side = "before"
		}
		if _, err := fixtureHover(t.Context(), navigator, snapshot, side, 1); err != nil {
			t.Fatal(err)
		}
	}
	closed := make(chan struct{})
	go func() {
		navigator.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("teardown hung on a descendant holding stdout")
	}
}

func TestSanitizeNavigationOmitsOutsideLocations(t *testing.T) {
	tree := filepath.Join(t.TempDir(), "after")
	inside := sourceURI(filepath.Join(tree, "pkg", "main.go"))
	location := func(uri string) map[string]any {
		return map[string]any{"uri": uri, "range": map[string]any{"start": map[string]int{"line": 1}}}
	}
	raw, _ := json.Marshal([]any{location(inside), location("file:///usr/local/go/src/fmt/print.go"), location("jdt://contents/Foo.class")})
	result, omitted, err := sanitizeNavigation(tree, raw)
	if err != nil || omitted != 2 || !strings.Contains(string(result), `"uri":"pkg/main.go"`) || strings.Contains(string(result), "print.go") {
		t.Fatalf("partial locations = %s, %d, %v", result, omitted, err)
	}

	raw, _ = json.Marshal([]any{map[string]any{"targetUri": "file:///usr/local/go/src/fmt/print.go"}})
	if _, omitted, err := sanitizeNavigation(tree, raw); !errors.Is(err, ErrNavigationLocation) || omitted != 1 {
		t.Fatalf("only outside locations = %d, %v", omitted, err)
	}

	raw, _ = json.Marshal(map[string]any{"changes": map[string]any{inside: []any{}, "file:///usr/local/go/src/fmt/print.go": []any{}}})
	if _, _, err := sanitizeNavigation(tree, raw); err == nil {
		t.Fatal("accepted a workspace edit outside the snapshot")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	hover := "defined in " + filepath.Join(tree, "pkg", "main.go") + " and " + filepath.Join(home, "go", "pkg", "mod", "x.go") + " via " + inside
	raw, _ = json.Marshal(map[string]any{"contents": map[string]string{"kind": "markdown", "value": hover}})
	result, _, err = sanitizeNavigation(tree, raw)
	if err != nil || strings.Contains(string(result), tree) || strings.Contains(string(result), home) ||
		!strings.Contains(string(result), "defined in pkg/main.go and ~/go/pkg/mod/x.go via pkg/main.go") {
		t.Fatalf("hover scrub = %s, %v", result, err)
	}

	replacement := filepath.Join(home, "fixture.go")
	raw, _ = json.Marshal(map[string]any{"changes": map[string]any{inside: []map[string]string{{"newText": replacement}}}})
	result, _, err = sanitizeNavigation(tree, raw)
	if err != nil || !strings.Contains(string(result), replacement) {
		t.Fatalf("replacement text changed: %s, %v", result, err)
	}
}
