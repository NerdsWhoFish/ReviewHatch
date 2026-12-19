package reviewtools

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const pushDiagnosticsQuiet = 200 * time.Millisecond

var errInvalidDiagnostics = errors.New("language server returned invalid diagnostics")

func usesGopls(profile LSPProfile) bool {
	return len(profile.Command) != 0 && filepath.Base(profile.Command[0]) == "gopls"
}

// CheckProject prepares the proposed side for navigation and checks the
// diagnostics of changed source files with configured language servers.
func (n *Navigator) CheckProject(ctx context.Context, snapshot *Snapshot, paths []string, project, cache string, profiles []LSPProfile) ([]Finding, error) {
	var findings []Finding
	for _, path := range paths {
		profile := matchingServer(profiles, path)
		if profile == nil {
			continue
		}
		values, err := n.checkDocument(ctx, snapshot, path, project, cache, *profile)
		if err != nil {
			return findings, &checkFailure{
				name: profile.Name, cause: err, kind: "language_server",
				hint: "Verify the language server can open the frozen workspace and complete its supported diagnostic requests within its timeout.",
			}
		}
		findings = append(findings, values...)
		if len(findings) > 2048 {
			return nil, CheckFailure(profile.Name, errInvalidDiagnostics)
		}
		if slices.ContainsFunc(values, func(finding Finding) bool { return finding.Blocking }) {
			return findings, nil
		}
	}
	return findings, nil
}

func (n *Navigator) checkDocument(ctx context.Context, snapshot *Snapshot, path, project, cache string, profile LSPProfile) ([]Finding, error) {
	if snapshot == nil || snapshot.NavigationLimited() {
		return nil, ErrNavigationContext
	}
	tree, err := snapshot.tree("after")
	if err != nil {
		return nil, err
	}
	source, err := snapshot.ReadFile("after", path)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(source) {
		return nil, errors.New("diagnostic document is not UTF-8")
	}
	workspace := snapshotLanguageWorkspace(snapshot, tree, project, path, "after", cache, profile)
	uri := sourceURI(filepath.Join(tree, filepath.FromSlash(path)))
	var findings []Finding
	_, err = n.dispatch(ctx, workspace, profile, "diagnostics", func(ctx context.Context, session *languageSession) (NavigationResult, error) {
		if err := session.openDocument(uri, string(source)); err != nil {
			return NavigationResult{}, err
		}
		var err error
		findings, err = session.client.checkDiagnostics(ctx, uri, path, tree)
		return NavigationResult{}, err
	})
	if err != nil {
		return nil, err
	}
	return findings, nil
}

type diagnosticInbox struct {
	mu      sync.Mutex
	uri     string
	version int
	result  json.RawMessage
	changed chan struct{}
}

func (c *lspClient) watchDiagnostics(uri string, version int) {
	inbox := &c.diagnostics
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.uri, inbox.version = uri, version
	inbox.result, inbox.changed = nil, make(chan struct{})
}

func (c *lspClient) publishDiagnostics(raw json.RawMessage) {
	var report struct {
		URI         string          `json:"uri"`
		Version     *int            `json:"version"`
		Diagnostics json.RawMessage `json:"diagnostics"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return
	}
	inbox := &c.diagnostics
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	if inbox.changed == nil || inbox.uri != report.URI || (report.Version != nil && *report.Version != inbox.version) {
		return
	}
	inbox.result = report.Diagnostics
	if inbox.result == nil {
		inbox.result = json.RawMessage("null")
	}
	close(inbox.changed)
	inbox.changed = make(chan struct{})
}

func (c *lspClient) checkDiagnostics(ctx context.Context, uri, path, tree string) ([]Finding, error) {
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(attribute.Bool("reviewhatch.lsp.pull_diagnostics", c.pullDiagnostics))
	if c.pullDiagnostics {
		params := map[string]any{"textDocument": map[string]string{"uri": uri}}
		raw, err := c.call(ctx, "textDocument/diagnostic", params)
		if err != nil {
			return nil, err
		}
		var report struct {
			Kind  string          `json:"kind"`
			Items json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &report); err != nil {
			return nil, errInvalidDiagnostics
		}
		// Gopls v0.25 returns the full report with an empty discriminator.
		if report.Kind != "full" && (report.Kind != "" || !usesGopls(c.profile)) {
			return nil, errInvalidDiagnostics
		}
		span.SetAttributes(attribute.Bool("reviewhatch.lsp.report_received", true))
		return parseDiagnostics(path, tree, c.profile.Name, report.Items)
	}
	for {
		inbox := &c.diagnostics
		inbox.mu.Lock()
		raw, changed := inbox.result, inbox.changed
		inbox.mu.Unlock()
		var findings []Finding
		if raw != nil {
			span.SetAttributes(attribute.Bool("reviewhatch.lsp.report_received", true))
			var err error
			findings, err = parseDiagnostics(path, tree, c.profile.Name, raw)
			if err != nil || slices.ContainsFunc(findings, func(finding Finding) bool { return finding.Blocking }) {
				return findings, err
			}
		}
		// Push diagnostics have no completion signal and some servers
		// publish only on errors. A quiet interval bounds this observation.
		timer := time.NewTimer(pushDiagnosticsQuiet)
		select {
		case <-timer.C:
			select {
			case <-changed:
				continue
			default:
				span.SetAttributes(attribute.Bool("reviewhatch.lsp.report_received", raw != nil))
				return findings, nil
			}
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-c.readDone:
			timer.Stop()
			return nil, c.readErr
		case <-changed:
			timer.Stop()
		}
	}
}

func parseDiagnostics(path, tree, profile string, raw json.RawMessage) ([]Finding, error) {
	var diagnostics []struct {
		Range struct {
			Start *struct{ Line, Character int } `json:"start"`
		} `json:"range"`
		Severity int             `json:"severity"`
		Code     json.RawMessage `json:"code"`
		Message  string          `json:"message"`
	}
	if err := json.Unmarshal(raw, &diagnostics); err != nil || diagnostics == nil || len(diagnostics) > 2048 {
		return nil, errInvalidDiagnostics
	}
	severities := [...]string{"error", "error", "warning", "info", "hint"}
	findings := make([]Finding, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		start := diagnostic.Range.Start
		message := strings.TrimSpace(strings.ReplaceAll(diagnostic.Message, tree+string(filepath.Separator), ""))
		if start == nil || start.Line < 0 || start.Line > maxSourceFile || start.Character < 0 || start.Character > maxSourceFile ||
			diagnostic.Severity < 0 || diagnostic.Severity >= len(severities) || message == "" {
			return nil, errInvalidDiagnostics
		}
		var code string
		if len(diagnostic.Code) != 0 && json.Unmarshal(diagnostic.Code, &code) != nil {
			var number int64
			if json.Unmarshal(diagnostic.Code, &number) == nil {
				code = string(diagnostic.Code)
			}
		}
		severity := severities[diagnostic.Severity]
		findings = append(findings, Finding{
			Linter: profile, Path: path, Line: start.Line + 1, Column: start.Character + 1,
			Rule: code, Severity: severity, Message: message, Blocking: severity == "error",
		})
	}
	return findings, nil
}
