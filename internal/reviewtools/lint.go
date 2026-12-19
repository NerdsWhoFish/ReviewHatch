package reviewtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type Finding struct {
	Linter   string `json:"linter"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Blocking bool   `json:"blocking"`
}

type checkFailure struct {
	name  string
	cause error
	kind  string
	hint  string
}

func CheckFailure(name string, cause error) error {
	return &checkFailure{name: name, cause: cause}
}

func (e *checkFailure) Error() string {
	return fmt.Sprintf("check %s: %v", e.name, e.cause)
}

func (e *checkFailure) Unwrap() error { return e.cause }

func (e *checkFailure) CheckFailureKind() string {
	if e.kind != "" {
		return e.kind
	}
	var detail interface{ CheckFailureKind() string }
	if errors.As(e.cause, &detail) {
		return detail.CheckFailureKind()
	}
	return "unknown"
}

func (e *checkFailure) CheckMessage() string {
	var detail interface{ CheckMessage() string }
	if errors.As(e.cause, &detail) {
		return detail.CheckMessage()
	}
	hint := e.hint
	if hint == "" {
		hint = "Check the configured tools and workspace."
	}
	return fmt.Sprintf("Required check %s could not finish. %s", e.name, hint)
}

// Lint runs configured required checks against the proposed side of a snapshot.
// A tool failure is returned separately from findings.
func Lint(ctx context.Context, snapshot *Snapshot, profiles []LintProfile) ([]Finding, error) {
	if err := ValidateProfiles(profiles, nil); err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, nil
	}
	if snapshot == nil {
		return nil, errors.New("lint requires a frozen snapshot")
	}
	tree, _ := snapshot.tree("after")
	changed, err := snapshot.changedPaths()
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, profile := range profiles {
		if profile.Disabled {
			continue
		}
		groups := lintGroups(tree, changed, profile)
		if len(groups) != 0 && !fileScoped(profile) {
			if err := snapshot.requireLintInputs(profile); err != nil {
				return findings, CheckFailure(profile.Name, err)
			}
		}
		var roots []string
		for root := range groups {
			roots = append(roots, root)
		}
		slices.Sort(roots)
		for _, root := range roots {
			files := groups[root]
			size := len(files)
			if profile.Scope == "file" {
				size = 1
			}
			for batch := range slices.Chunk(files, size) {
				results, err := runLint(ctx, tree, root, batch, profile, snapshot.lintCache)
				if err != nil {
					return findings, err
				}
				findings = append(findings, results...)
				if len(findings) > 2048 {
					return nil, CheckFailure(profile.Name, errors.New("lint findings exceed the review limit"))
				}
			}
		}
	}
	return findings, nil
}

func HasLinter(profiles []LintProfile, path string) bool {
	return slices.ContainsFunc(profiles, func(profile LintProfile) bool {
		return !profile.Disabled && matches(profile.Files, path)
	})
}

func lintGroups(tree string, changed []string, profile LintProfile) map[string][]string {
	groups := make(map[string][]string)
	markers := append(slices.Clone(profile.RootMarkers), profile.ConfigFiles...)
	for _, name := range changed {
		if !matches(profile.Files, name) {
			continue
		}
		absolute := filepath.Join(tree, filepath.FromSlash(name))
		if fileScoped(profile) {
			if info, err := os.Stat(absolute); err != nil || !info.Mode().IsRegular() {
				continue
			}
			if !matchesShell(absolute, profile.Shell) {
				continue
			}
		}
		root := projectRoot(tree, name, markers)
		if profile.RequireRootMarker && !hasRootMarker(root, markers) {
			continue
		}
		relative, _ := filepath.Rel(root, absolute)
		groups[root] = append(groups[root], "./"+relative)
	}
	return groups
}

func matchesShell(name, shell string) bool {
	if shell == "" {
		return true
	}
	zsh := strings.EqualFold(filepath.Ext(name), ".zsh")
	if !zsh {
		file, err := os.Open(name)
		if err != nil {
			return false
		}
		defer func() { _ = file.Close() }()
		var start [128]byte
		n, _ := file.Read(start[:])
		first, _, _ := strings.Cut(string(start[:n]), "\n")
		zsh = strings.HasPrefix(first, "#!") && strings.Contains(first, "zsh")
	}
	return zsh == (shell == "zsh")
}

func hasRootMarker(root string, markers []string) bool {
	for _, marker := range markers {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(marker))); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func projectRoot(tree, file string, markers []string) string {
	if len(markers) == 0 {
		return tree
	}
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		absolute := filepath.Join(tree, filepath.FromSlash(dir))
		if hasRootMarker(absolute, markers) {
			return absolute
		}
		if dir == "." {
			return tree
		}
	}
}

func runLint(parent context.Context, tree, root string, files []string, profile LintProfile, lintCache string) ([]Finding, error) {
	timeout := toolTimeout(profile.TimeoutSeconds)
	tracer := trace.SpanFromContext(parent).TracerProvider().Tracer(telemetryScope)
	spanCtx, span := tracer.Start(parent, "review.lint.run", trace.WithAttributes(
		attribute.String("reviewhatch.lint.scope", lintScope(profile)),
		attribute.Int("reviewhatch.lint.files", len(files)),
	))
	defer span.End()
	release, err := acquireToolSlot(spanCtx)
	if err != nil {
		if err := parent.Err(); err != nil {
			return nil, err
		}
		span.SetAttributes(attribute.String("reviewhatch.check.failure_kind", "tool_slot"))
		span.SetStatus(codes.Error, "tool slot unavailable")
		return nil, CheckFailure(profile.Name, err)
	}
	defer release()
	ctx, cancel := boundedContext(spanCtx, profile.TimeoutSeconds)
	defer cancel()
	failure := func(kind, hint string, cause error) error {
		span.SetAttributes(attribute.String("reviewhatch.check.failure_kind", kind))
		span.SetStatus(codes.Error, "lint failed")
		return &checkFailure{name: profile.Name, kind: kind, hint: hint, cause: cause}
	}
	contextFailure := func() error {
		if err := parent.Err(); err != nil {
			return err
		}
		return failure("timeout", fmt.Sprintf("Timed out after %s. Adjust timeoutSeconds or narrow the check's scope.", timeout), ctx.Err())
	}
	prepareStart := time.Now()
	command := lintCommand(profile, files)
	cmd, cleanup, err := newIsolatedCommand(ctx, tree, root, command, profile.RuntimePaths, goCaches{modules: profile.GoModuleCache, build: profile.GoBuildCache, project: lintCache, trimpath: true})
	span.SetAttributes(attribute.Int64("reviewhatch.lint.prepare_ms", time.Since(prepareStart).Milliseconds()),
		attribute.Bool("reviewhatch.lint.shared_cache", lintCache != ""))
	if err != nil {
		if ctx.Err() != nil {
			return nil, contextFailure()
		}
		hint := "Could not prepare the tool sandbox. Check the broker host and linter profile."
		var detail toolSetupError
		if errors.As(err, &detail) {
			hint = detail.Error()
		}
		return nil, failure("tool_setup", hint, err)
	}
	defer cleanup()
	var output, stderr cappedOutput
	cmd.Stdout, cmd.Stderr = &output, &stderr
	runStart := time.Now()
	err = cmd.Run()
	span.SetAttributes(attribute.Int64("reviewhatch.lint.run_ms", time.Since(runStart).Milliseconds()))
	if ctx.Err() != nil {
		return nil, contextFailure()
	}
	outputLimit := "The linter output exceeded the review limit. Reduce the scope or disable extra output."
	if output.overflow || stderr.overflow {
		return nil, failure("output_limit", outputLimit, errors.New("tool output exceeded the limit"))
	}
	findingsExit := err != nil
	if err != nil {
		var exited *exec.ExitError
		codes := profile.FindingExitCodes
		if len(codes) == 0 {
			codes = []int{1}
		}
		if !errors.As(err, &exited) {
			return nil, failure("tool_start", "Could not start the isolated linter. Check that the configured tool and sandbox can run on the broker host.", err)
		}
		if !slices.Contains(codes, exited.ExitCode()) {
			hint := "The linter terminated before producing results. Run the configured command in the project to diagnose it."
			if code := exited.ExitCode(); code >= 0 {
				hint = fmt.Sprintf("The linter exited with unexpected status %d. Run the configured command in the project to diagnose it.", code)
			}
			return nil, failure("tool_exit", hint, err)
		}
	}
	data := output.data.Bytes()
	if profile.Format == "locations" && stderr.data.Len() > 0 {
		if len(data)+stderr.data.Len()+1 > toolOutputLimit {
			return nil, failure("output_limit", outputLimit, errors.New("tool output exceeded the limit"))
		}
		data = bytes.Join([][]byte{data, stderr.data.Bytes()}, []byte("\n"))
	}
	findings, err := decodeFindings(data, tree, root, profile)
	if err != nil {
		return nil, failure("invalid_results", "ReviewRabbit could not read the linter results. Verify the command and the configured findings format.", err)
	}
	if findingsExit && len(findings) == 0 {
		return nil, failure("missing_findings", "The linter exited with a findings status but reported no findings. Verify the command output and findingExitCodes.", errors.New("no findings for a findings exit status"))
	}
	span.SetAttributes(attribute.Int("reviewhatch.lint.findings", len(findings)))
	return findings, nil
}

func lintScope(profile LintProfile) string {
	if profile.Scope == "" {
		return "project"
	}
	return profile.Scope
}

func lintCommand(profile LintProfile, files []string) []string {
	command := make([]string, 0, len(profile.Command)+len(files))
	usesFiles := false
	for _, arg := range profile.Command {
		if arg == "{files}" {
			command = append(command, files...)
			usesFiles = true
		} else {
			command = append(command, arg)
		}
	}
	if !usesFiles && fileScoped(profile) {
		command = append(command, files...)
	}
	return command
}

// A recognized severity blocks only when listed in blockingSeverities. Any
// other, such as a numeric level or HIGH, blocks unless nonBlockingSeverities
// lists it, so an unfamiliar tool cannot fail open.
var knownSeverities = []string{"error", "fatal", "warning", "warn", "info", "information", "note", "hint", "style", "suggestion", "none"}

func blockingSeverity(profile LintProfile, severity string) bool {
	blocking := profile.BlockingSeverities
	if len(blocking) == 0 {
		blocking = []string{"error", "fatal"}
	}
	same := func(candidate string) bool { return strings.EqualFold(candidate, severity) }
	switch {
	case slices.ContainsFunc(blocking, same):
		return true
	case slices.ContainsFunc(profile.NonBlockingSeverities, same):
		return false
	default:
		return !slices.ContainsFunc(knownSeverities, same)
	}
}

func decodeFindings(raw []byte, tree, root string, profile LintProfile) ([]Finding, error) {
	var findings []Finding
	var err error
	switch profile.Format {
	case "locations":
		findings, err = locationFindings(raw)
	case "eslint":
		findings, err = eslintFindings(raw)
	case "sarif":
		findings, err = sarifFindings(raw)
	case "paths":
		for line := range strings.SplitSeq(string(raw), "\n") {
			if name := strings.TrimSuffix(line, "\r"); name != "" {
				findings = append(findings, Finding{Path: name, Message: "File requires formatting."})
			}
		}
	default:
		findings, err = jsonFindings(raw, profile)
	}
	if err != nil {
		return nil, err
	}
	for index := range findings {
		finding := &findings[index]
		finding.Linter = profile.Name
		finding.Path, err = toolPath(tree, root, finding.Path)
		if err != nil {
			return nil, err
		}
		finding.Severity = strings.ToLower(finding.Severity)
		if finding.Severity == "" {
			finding.Severity = "error"
		}
		finding.Blocking = blockingSeverity(profile, finding.Severity)
		if finding.Message == "" || len(finding.Message) > 8192 || !validLabel(finding.Severity) ||
			finding.Line < 0 || finding.Column < 0 || len(finding.Rule) > 512 {
			return nil, errors.New("malformed lint finding")
		}
	}
	return findings, nil
}

func parseToolJSON(input []byte, output any) error {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	if err := decoder.Decode(output); err != nil {
		return errors.New("unreadable linter output")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("linter output must contain one JSON document")
	}
	return nil
}

func jsonFindings(raw []byte, profile LintProfile) ([]Finding, error) {
	var document any
	if err := parseToolJSON(raw, &document); err != nil {
		return nil, err
	}
	if profile.FindingsPath != "" {
		document = field(document, profile.FindingsPath)
	}
	items, ok := document.([]any)
	if !ok {
		return nil, errors.New("linter output is missing a findings array")
	}
	findings := make([]Finding, 0, len(items))
	for _, item := range items {
		text := func(name string) string {
			key := profile.Fields[name]
			if key == "" {
				key = name
			}
			switch value := field(item, key).(type) {
			case string:
				return value
			case json.Number:
				return value.String()
			default:
				return ""
			}
		}
		line, _ := strconv.Atoi(text("line"))
		column, _ := strconv.Atoi(text("column"))
		findings = append(findings, Finding{Path: text("path"), Line: line, Column: column, Severity: text("severity"), Rule: text("rule"), Message: text("message")})
	}
	return findings, nil
}

func field(value any, key string) any {
	for _, segment := range strings.Split(key, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[segment]
	}
	return value
}

func eslintFindings(raw []byte) ([]Finding, error) {
	var results []struct {
		FilePath string
		Messages []struct {
			Line, Column, Severity int
			RuleID, Message        string
			Fatal                  bool
		}
	}
	if err := parseToolJSON(raw, &results); err != nil || results == nil {
		return nil, errors.New("invalid ESLint results")
	}
	var findings []Finding
	for _, result := range results {
		for _, message := range result.Messages {
			severity := "warning"
			if message.Fatal {
				severity = "fatal"
			} else if message.Severity == 2 {
				severity = "error"
			}
			findings = append(findings, Finding{Path: result.FilePath, Line: message.Line, Column: message.Column, Severity: severity, Rule: message.RuleID, Message: message.Message})
		}
	}
	return findings, nil
}

type sarifRule struct {
	ID                   string
	DefaultConfiguration struct{ Level string }
}

type sarifRuleReference struct {
	ID    string
	Index *int
}

func sarifFindings(raw []byte) ([]Finding, error) {
	var report struct {
		Runs []struct {
			Tool struct {
				Driver struct{ Rules []sarifRule }
			}
			Results []struct {
				RuleID, Level, Kind string
				RuleIndex           *int
				Rule                *sarifRuleReference
				Message             struct{ Text string }
				Locations           []struct {
					PhysicalLocation struct {
						ArtifactLocation struct{ URI string }
						Region           struct{ StartLine, StartColumn int }
					}
				}
			}
		}
	}
	if err := parseToolJSON(raw, &report); err != nil || report.Runs == nil {
		return nil, errors.New("invalid SARIF results")
	}
	var findings []Finding
	for _, run := range report.Runs {
		for _, result := range run.Results {
			// SARIF 2.1.0 section 3.27.10: only a failing result takes its
			// level from the rule's default configuration, then warning.
			switch result.Kind {
			case "pass", "notApplicable":
				continue
			}
			reference := sarifRuleReference{ID: result.RuleID, Index: result.RuleIndex}
			if result.Rule != nil {
				if reference.ID == "" {
					reference.ID = result.Rule.ID
				}
				if reference.Index == nil {
					reference.Index = result.Rule.Index
				}
			}
			finding := Finding{Rule: reference.ID, Severity: result.Level, Message: result.Message.Text}
			if finding.Severity == "" && result.Kind != "" && result.Kind != "fail" {
				finding.Severity = "none"
			}
			if finding.Severity == "" {
				finding.Severity = sarifDefaultLevel(run.Tool.Driver.Rules, reference)
			}
			if len(result.Locations) > 0 {
				location := result.Locations[0].PhysicalLocation
				finding.Path = location.ArtifactLocation.URI
				finding.Line, finding.Column = location.Region.StartLine, location.Region.StartColumn
			}
			findings = append(findings, finding)
		}
	}
	return findings, nil
}

func sarifDefaultLevel(rules []sarifRule, reference sarifRuleReference) string {
	var rule *sarifRule
	if index := reference.Index; index != nil && *index >= 0 && *index < len(rules) {
		rule = &rules[*index]
	} else if reference.ID != "" {
		for candidate := range rules {
			if rules[candidate].ID == reference.ID {
				rule = &rules[candidate]
				break
			}
		}
	}
	if rule != nil && rule.DefaultConfiguration.Level != "" {
		return rule.DefaultConfiguration.Level
	}
	return "warning"
}

func toolPath(tree, root, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if strings.Contains(name, "://") {
		parsed, err := url.Parse(name)
		if err != nil || parsed.Scheme != "file" || parsed.Host != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", errors.New("tool result is not a local source path")
		}
		name = parsed.Path
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	relative, err := filepath.Rel(tree, filepath.Clean(name))
	if err != nil || !sourcePath(filepath.ToSlash(relative)) {
		return "", errors.New("tool result points outside the snapshot")
	}
	return filepath.ToSlash(relative), nil
}
