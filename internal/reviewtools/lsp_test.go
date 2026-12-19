package reviewtools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func navigateOnce(ctx context.Context, snapshot *Snapshot, profiles []LSPProfile, request NavigationRequest) (NavigationResult, error) {
	navigator := NewNavigator(profiles)
	defer navigator.Close()
	return navigator.Navigate(ctx, snapshot, request)
}

func TestNativeLanguageServers(t *testing.T) {
	if os.Getenv("REVIEWHATCH_TEST_NATIVE") == "" {
		t.Skip("set REVIEWHATCH_TEST_NATIVE to exercise installed gopls and tofu-ls")
	}
	needToolSandbox(t)
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	tofuLS, err := exec.LookPath("tofu-ls")
	if err != nil {
		t.Fatal(err)
	}
	goEnv, err := exec.CommandContext(t.Context(), "go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	goRoot := strings.TrimSpace(string(goEnv))
	root := t.TempDir()
	writeFixture(t, root, "go.mod", "module example.com/review\n\ngo 1.25\n")
	const goBefore = "package review\nfunc value() int { return 1 }\nvar Use = value()\nvar selected Target\nvar _ Interface = Target{}\n"
	writeFixture(t, root, "main.go", goBefore)
	writeFixture(t, root, "types.go", "package review\ntype Interface interface{ Run() }\ntype Target struct{}\nfunc (Target) Run() {}\n")
	const tofuBefore = "locals { n = 1 }\noutput \"n\" { value = local.n }\n"
	writeFixture(t, root, "main.tf", tofuBefore)
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", Before: new(goBefore), After: new(strings.Replace(goBefore, "return 1", "return 2", 1))}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	profiles := []LSPProfile{
		{
			Name: "gopls", Command: []string{gopls}, Files: []string{"**/*.go"},
			RuntimePaths: []string{goRoot, filepath.Join(goRoot, "bin")},
			RootMarkers:  []string{"go.mod"}, LanguageID: "go", TimeoutSeconds: 60,
		},
		{Name: "tofu-ls", Command: []string{tofuLS, "serve"}, Files: []string{"**/*.tf"}, LanguageID: "terraform"},
	}
	navigator := NewNavigator(profiles)
	t.Cleanup(navigator.Close)
	for _, test := range []struct {
		request NavigationRequest
		want    string
	}{
		{NavigationRequest{Path: "main.go", Side: "after", Action: "definition", Line: 3, Column: 12}, "main.go"},
		{NavigationRequest{Path: "main.go", Side: "after", Action: "references", Line: 3, Column: 12}, "main.go"},
		{NavigationRequest{Path: "main.go", Side: "after", Action: "typeDefinition", Line: 4, Column: 5}, "types.go"},
		{NavigationRequest{Path: "main.go", Side: "after", Action: "implementation", Line: 5, Column: 7}, "types.go"},
		{NavigationRequest{Path: "main.go", Side: "after", Action: "hover", Line: 4, Column: 5}, "Target"},
		{NavigationRequest{Path: "main.tf", Side: "after", Action: "documentSymbol"}, "output"},
	} {
		t.Run(test.request.Action, func(t *testing.T) {
			result, err := navigator.Navigate(t.Context(), snapshot, test.request)
			if err != nil || !bytes.Contains(result.Result, []byte(test.want)) {
				t.Errorf("%s = %s, %v (available: %v)", test.request.Path, result.Result, err, result.Actions)
			}
		})
	}
	t.Run("diagnostics", func(t *testing.T) {
		const brokenGo = "package review\nvar _ int = \"wrong type\"\n"
		const brokenTofu = "locals { n = }\n"
		broken, err := Capture(Revision{Root: root, Files: []File{
			{Path: "main.go", Before: new(goBefore), After: new(brokenGo)},
			{Path: "main.tf", Before: new(tofuBefore), After: new(brokenTofu)},
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = broken.Close() })
		findings, err := navigator.CheckProject(t.Context(), broken, []string{"main.go"}, root, "", profiles)
		if err != nil || len(findings) == 0 || !findings[0].Blocking {
			t.Fatalf("gopls type error = %+v, %v", findings, err)
		}
		findings, err = navigator.CheckProject(t.Context(), broken, []string{"main.tf"}, root, "", profiles)
		if err != nil || len(findings) == 0 || !findings[0].Blocking {
			t.Fatalf("tofu-ls syntax error = %+v, %v", findings, err)
		}
		findings, err = navigator.CheckProject(t.Context(), snapshot, []string{"main.go", "main.tf"}, root, "", profiles)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range findings {
			if finding.Blocking {
				t.Errorf("valid project diagnostic = %+v", finding)
			}
		}
	})
}

func TestNavigationOnFrozenRevision(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	writeFixture(t, root, "main.go", "😀before\n")
	writeFixture(t, root, "definition.go", "declaration")
	writeFixture(t, root, "main.tf", "terraform")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", Before: new("😀before\n"), After: new("😀after\n")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(language string) []string {
		return []string{executable, "-test.run=^TestLSPFixtureProcess$", "--", "lsp-fixture-" + language}
	}
	profiles := []LSPProfile{
		{Name: "go", Files: []string{"**/*.go"}, LanguageID: "go", Command: command("go")},
		{Name: "terraform", Files: []string{"**/*.tf"}, LanguageID: "terraform", Command: command("terraform")},
	}
	for _, test := range []struct {
		path    string
		actions []string
	}{
		{"main.go", []string{"definition", "references", "hover", "codeAction", "rename"}},
		{"main.tf", []string{"hover"}},
		{"main.json", []string{}},
	} {
		options, err := navigateOnce(t.Context(), snapshot, profiles, NavigationRequest{Path: test.path, Side: "after", Action: "capabilities"})
		if err != nil || !reflect.DeepEqual(options.Actions, test.actions) {
			t.Fatalf("%s capabilities: %v, %v", test.path, options.Actions, err)
		}
	}
	if !HasLanguageServer(profiles, "main.go") || HasLanguageServer(profiles, "main.json") ||
		HasLanguageServer(profiles, "../main.go") {
		t.Fatal("incorrect language-server profile coverage")
	}
	for _, test := range []struct {
		column  int
		actions []string
	}{
		{1, []string{"definition", "references", "hover", "rename"}},
		{3, []string{"definition", "references", "hover", "codeAction", "rename"}},
	} {
		options, err := navigateOnce(t.Context(), snapshot, profiles, NavigationRequest{
			Path: "main.go", Side: "after", Line: 1, Column: test.column, Action: "capabilities",
		})
		if err != nil || !reflect.DeepEqual(options.Actions, test.actions) {
			t.Fatalf("column %d capabilities: %v, %v", test.column, options.Actions, err)
		}
	}
	request := NavigationRequest{Path: "main.go", Side: "before", Action: "definition", Line: 1, Column: 3}
	result, err := navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || string(result.Result) != `{"uri":"definition.go"}` {
		t.Fatalf("before definition = %s, %v", result.Result, err)
	}
	request.Side = "after"
	request.Action = "hover"
	result, err = navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || !bytes.Contains(result.Result, []byte("after")) {
		t.Fatalf("after hover = %s, %v", result.Result, err)
	}
	request.Column = 2
	if _, err := navigateOnce(t.Context(), snapshot, profiles, request); err == nil {
		t.Fatal("accepted position crossing a surrogate pair")
	}
	request.Column = 3
	request.Action = "references"
	if _, err := navigateOnce(t.Context(), snapshot, profiles, request); err == nil {
		t.Fatal("accepted reference outside workspace")
	}
	request.Action = "rename"
	request.NewName = "renamed"
	result, err = navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || string(result.Result) != `{"changes":{"main.go":[{"newText":"renamed"}]}}` {
		t.Fatalf("rename preview = %s, %v", result.Result, err)
	}
	request.Action = "codeAction"
	result, err = navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || string(result.Result) != `[{"edit":{"changes":{"main.go":[{"newText":"fix"}]}},"title":"Preview fix"}]` {
		t.Fatalf("fix preview = %s, %v", result.Result, err)
	}
	if text, err := snapshot.ReadFile("after", "main.go"); err != nil || string(text) != "😀after\n" {
		t.Fatalf("preview modified source: %q, %v", text, err)
	}
	profiles[0].Command = command("broken")
	request.Action = "capabilities"
	if _, err := navigateOnce(t.Context(), snapshot, profiles, request); err == nil {
		t.Fatal("did not report language server error")
	}
	profiles[0].Command = command("terraform")
	result, err = navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || !reflect.DeepEqual(result.Actions, []string{"hover"}) {
		t.Fatalf("replaced capabilities: %v, %v", result.Actions, err)
	}
	noActions, err := navigateOnce(t.Context(), snapshot, profiles, NavigationRequest{Path: "main.go", Side: "after", Action: "codeAction", Line: 1})
	if err != nil || len(noActions.Result) != 0 {
		t.Fatalf("line action probe without a provider = %s, %v", noActions.Result, err)
	}
	profiles[0].Disabled = true
	result, err = navigateOnce(t.Context(), snapshot, profiles, request)
	if err != nil || len(result.Actions) != 0 {
		t.Fatalf("disabled capabilities: %v, %v", result.Actions, err)
	}
	profiles[0].Disabled, profiles[0].Command = false, command("timeout")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := navigateOnce(ctx, snapshot, profiles, request); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("interrupted language server returned %v", err)
	}
}

func TestNavigatorReusesServersAndReplacesDeadOnes(t *testing.T) {
	needToolSandbox(t)
	root := t.TempDir()
	before, after := "before\n", "after\n"
	writeFixture(t, root, "main.go", before)
	writeFixture(t, root, "neighbor.go", "neighbor\n")
	snapshot, err := Capture(Revision{Root: root, Files: []File{{Path: "main.go", Before: &before, After: &after}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	navigator := NewNavigator([]LSPProfile{{
		Name: "fixture", Files: []string{"**/*.go"}, LanguageID: "go",
		Command: []string{executable, "-test.run=^TestLSPFixtureProcess$", "--", "lsp-fixture-go"},
	}})
	t.Cleanup(navigator.Close)
	hover := func(side, path string) (string, string) {
		t.Helper()
		result, err := navigator.Navigate(t.Context(), snapshot, NavigationRequest{
			Path: path, Side: side, Action: "hover", Line: 1, Column: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Instance string
			Contents string
		}
		if err := json.Unmarshal(result.Result, &got); err != nil || got.Instance == "" {
			t.Fatalf("invalid fixture response %s: %v", result.Result, err)
		}
		return got.Instance, got.Contents
	}

	first, text := hover("after", "main.go")
	if text != after {
		t.Fatalf("after hover = %q", text)
	}
	if instance, text := hover("after", "neighbor.go"); instance != first || text != "neighbor\n" {
		t.Fatalf("neighbor hover used server %q (wanted %q) and returned %q", instance, first, text)
	}
	if instance, text := hover("before", "main.go"); instance == first || text != before {
		t.Fatalf("before hover used server %q and returned %q", instance, text)
	}
	if _, err := navigator.Navigate(t.Context(), snapshot, NavigationRequest{
		Path: "main.go", Side: "after", Action: "definition", Line: 1, Column: 1,
	}); err == nil {
		t.Fatal("expected the fixture server to exit on an invalid definition request")
	}
	if instance, text := hover("after", "main.go"); instance == first || text != after {
		t.Fatalf("restart hover used server %q and returned %q", instance, text)
	}

	navigator.mu.Lock()
	navigator.idle = time.Millisecond
	navigator.mu.Unlock()
	instance, _ := hover("after", "main.go")
	expired := time.After(5 * time.Second)
	for {
		navigator.mu.Lock()
		tree, _ := snapshot.tree("after")
		expiredSession := navigator.sessions[languageWorkspace{tree: tree, root: tree, profile: "fixture"}] == nil
		changed := navigator.changed
		navigator.mu.Unlock()
		if expiredSession {
			break
		}
		select {
		case <-changed:
		case <-expired:
			t.Fatal("idle server was not stopped")
		}
	}
	if replacement, _ := hover("after", "main.go"); replacement == instance {
		t.Fatal("an expired server was reused")
	}
}

func TestLSPFixtureProcess(t *testing.T) {
	variant := os.Args[len(os.Args)-1]
	if !strings.HasPrefix(variant, "lsp-fixture-") {
		return
	}
	if variant == "lsp-fixture-broken" {
		os.Exit(1)
	}
	if variant == "lsp-fixture-cache" && !verifyLSPFixtureCache() {
		os.Exit(1)
	}
	if variant == "lsp-fixture-timeout" {
		time.Sleep(5 * time.Second)
		os.Exit(1)
	}
	input := bufio.NewReader(os.Stdin)
	instance := rand.Text()
	type fixtureDocument struct {
		URI, Text string
		Version   int
	}
	var document fixtureDocument
	diagnostics := func() []map[string]any {
		items := []map[string]any{}
		if document.Text == "proposed failure\n" {
			position := map[string]int{"line": 0, "character": 2}
			items = append(items, map[string]any{
				"range": map[string]any{"start": position, "end": position},
				"code":  17, "severity": 1, "message": "frozen proposal has an error",
			})
		}
		return items
	}
	write := func(payload map[string]any) {
		payload["jsonrpc"] = "2.0"
		data, err := json.Marshal(payload)
		if err != nil {
			os.Exit(2)
		}
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
			os.Exit(2)
		}
	}
	for {
		message, err := readMessage(input)
		if err != nil {
			os.Exit(0)
		}
		var result any
		switch message.Method {
		case "initialize":
			capabilities := map[string]any{"hoverProvider": true}
			if variant == "lsp-fixture-go" {
				capabilities = map[string]any{
					"definitionProvider": true, "hoverProvider": true, "referencesProvider": true,
					"codeActionProvider": map[string]bool{"resolveProvider": true}, "renameProvider": true,
				}
			}
			if variant == "lsp-fixture-diagnostic-pull" || variant == "lsp-fixture-diagnostic-invalid-pull" {
				capabilities["diagnosticProvider"] = map[string]bool{"interFileDependencies": false, "workspaceDiagnostics": false}
			}
			result = map[string]any{"capabilities": capabilities}
		case "textDocument/didOpen":
			var params struct {
				TextDocument fixtureDocument
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				os.Exit(3)
			}
			document = params.TextDocument
			if variant == "lsp-fixture-diagnostic-push" {
				for _, publication := range []map[string]any{
					{"uri": document.URI + ".other", "version": document.Version, "diagnostics": diagnostics()},
					{"uri": document.URI, "version": document.Version - 1, "diagnostics": diagnostics()},
					{"uri": document.URI, "version": document.Version, "diagnostics": diagnostics()},
				} {
					write(map[string]any{"method": "textDocument/publishDiagnostics", "params": publication})
				}
			}
			continue
		case "textDocument/diagnostic":
			switch variant {
			case "lsp-fixture-diagnostic-pull":
				result = map[string]any{"kind": "full", "items": diagnostics()}
			case "lsp-fixture-diagnostic-invalid-pull":
				result = map[string]any{"kind": "unchanged"}
			default:
				os.Exit(6)
			}
		case "textDocument/definition":
			if document.Text != "😀before\n" || !bytes.Contains(message.Params, []byte(`"character":2`)) {
				os.Exit(4)
			}
			result = map[string]string{"uri": strings.TrimSuffix(document.URI, filepath.Base(document.URI)) + "definition.go"}
		case "textDocument/references":
			result = []map[string]string{{"uri": "file:///unapproved/outside.txt"}}
		case "textDocument/hover":
			if variant == "lsp-fixture-slow" && bytes.Contains(message.Params, []byte(`"line":1`)) {
				time.Sleep(1500 * time.Millisecond)
			}
			result = map[string]string{"contents": document.Text, "instance": instance}
			if variant == "lsp-fixture-env" {
				result = map[string]string{"contents": lspFixtureCacheState(), "instance": instance}
			}
		case "textDocument/rename":
			write(map[string]any{"id": 99, "method": "workspace/applyEdit", "params": map[string]any{}})
			reply, err := readMessage(input)
			if err != nil || string(reply.Result) != `{"applied":false}` {
				os.Exit(5)
			}
			result = map[string]any{"changes": map[string]any{document.URI: []map[string]string{{"newText": "renamed"}}}}
		case "textDocument/codeAction":
			if bytes.Contains(message.Params, []byte(`"character":0`)) {
				result = []map[string]any{{"title": "Disabled fix", "disabled": map[string]string{"reason": "No fix here"}}}
			} else {
				result = []map[string]any{{"title": "Preview fix", "data": map[string]string{"token": "fixture"}}}
			}
		case "codeAction/resolve":
			result = map[string]any{
				"title": "Preview fix", "command": "dangerous.command",
				"edit": map[string]any{"changes": map[string]any{document.URI: []map[string]string{{"newText": "fix"}}}},
			}
		default:
			continue
		}
		write(map[string]any{"id": message.ID, "result": result})
	}
}
