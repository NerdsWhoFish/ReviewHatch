package reviewtools

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

type LintProfile struct {
	Name               string            `yaml:"name"`
	Command            []string          `yaml:"command"`
	Files              []string          `yaml:"files"`
	RuntimePaths       []string          `yaml:"runtimePaths"`
	GoModuleCache      string            `yaml:"goModuleCache"`
	GoBuildCache       string            `yaml:"goBuildCache"`
	RootMarkers        []string          `yaml:"rootMarkers"`
	RequireRootMarker  bool              `yaml:"requireRootMarker"`
	TimeoutSeconds     int               `yaml:"timeoutSeconds"`
	Disabled           bool              `yaml:"disabled"`
	Scope              string            `yaml:"scope"`
	Shell              string            `yaml:"shell"`
	Format             string            `yaml:"format"`
	FindingsPath       string            `yaml:"findingsPath"`
	Fields             map[string]string `yaml:"fields"`
	ConfigFiles        []string          `yaml:"configFiles"`
	ContextFiles       []string          `yaml:"contextFiles"`
	BlockingSeverities []string          `yaml:"blockingSeverities"`
	// NonBlockingSeverities lists tool-specific severities that only report.
	// Any other unrecognized severity blocks.
	NonBlockingSeverities []string `yaml:"nonBlockingSeverities"`
	FindingExitCodes      []int    `yaml:"findingExitCodes"`
}

type LSPProfile struct {
	Name                  string         `yaml:"name"`
	Command               []string       `yaml:"command"`
	Files                 []string       `yaml:"files"`
	RuntimePaths          []string       `yaml:"runtimePaths"`
	GoModuleCache         string         `yaml:"goModuleCache"`
	GoBuildCache          string         `yaml:"goBuildCache"`
	RootMarkers           []string       `yaml:"rootMarkers"`
	TimeoutSeconds        int            `yaml:"timeoutSeconds"`
	Disabled              bool           `yaml:"disabled"`
	LanguageID            string         `yaml:"languageId"`
	Settings              map[string]any `yaml:"settings"`
	InitializationOptions map[string]any `yaml:"initializationOptions"`
}

// ValidateProfiles checks the operator configuration without running any tools.
func ValidateProfiles(lints []LintProfile, servers []LSPProfile) error {
	if len(lints) > 64 || len(servers) > 64 {
		return fmt.Errorf("maximum 64 linter and 64 language-server profiles")
	}
	names := make(map[string]bool)
	for index, p := range lints {
		if err := profileHeader(names, p.Name, p.Disabled, p.Command, p.Files, p.RuntimePaths, p.RootMarkers, p.TimeoutSeconds); err != nil {
			return fmt.Errorf("linters[%d]: %w", index, err)
		}
		if p.Disabled {
			continue
		}
		if p.GoModuleCache != "" && !absolutePath(p.GoModuleCache) {
			return fmt.Errorf("linters[%d]: goModuleCache must be an absolute directory", index)
		}
		if p.GoBuildCache != "" && !absolutePath(p.GoBuildCache) {
			return fmt.Errorf("linters[%d]: goBuildCache must be an absolute directory", index)
		}
		if err := lintOptions(p); err != nil {
			return fmt.Errorf("linters[%d]: %w", index, err)
		}
	}
	clear(names)
	for index, p := range servers {
		if err := profileHeader(names, p.Name, p.Disabled, p.Command, p.Files, p.RuntimePaths, p.RootMarkers, p.TimeoutSeconds); err != nil {
			return fmt.Errorf("languageServers[%d]: %w", index, err)
		}
		if !p.Disabled && !validLabel(p.LanguageID) {
			return fmt.Errorf("languageServers[%d]: invalid languageId", index)
		}
		if !p.Disabled && p.GoModuleCache != "" && !absolutePath(p.GoModuleCache) {
			return fmt.Errorf("languageServers[%d]: goModuleCache must be an absolute directory", index)
		}
		if !p.Disabled && p.GoBuildCache != "" && !absolutePath(p.GoBuildCache) {
			return fmt.Errorf("languageServers[%d]: goBuildCache must be an absolute directory", index)
		}
	}
	return nil
}

func lintOptions(p LintProfile) error {
	switch p.Scope {
	case "", "project", "files", "file":
	default:
		return fmt.Errorf("scope must be project, files, or file")
	}
	if p.RequireRootMarker && (fileScoped(p) || len(p.RootMarkers)+len(p.ConfigFiles) == 0) {
		return fmt.Errorf("requireRootMarker requires project scope and root markers or config files")
	}
	if p.Shell != "" && (!fileScoped(p) || (p.Shell != "sh" && p.Shell != "zsh")) {
		return fmt.Errorf("shell requires files or file scope and must be sh or zsh")
	}
	switch p.Format {
	case "", "json", "sarif", "eslint", "paths", "locations":
	default:
		return fmt.Errorf("format must be json, sarif, eslint, paths, or locations")
	}
	for _, name := range p.ConfigFiles {
		if !relativePath(name) {
			return fmt.Errorf("configFiles must contain relative paths")
		}
	}
	if fileScoped(p) && len(p.ContextFiles) != 0 {
		return fmt.Errorf("contextFiles requires project scope")
	}
	if err := validateGlobs(p.ContextFiles); err != nil {
		return fmt.Errorf("contextFiles: %w", err)
	}
	jsonFormat := p.Format == "" || p.Format == "json"
	if p.FindingsPath != "" && (!validLabel(p.FindingsPath) || !jsonFormat) {
		return fmt.Errorf("findingsPath requires a JSON field path")
	}
	for key, value := range p.Fields {
		switch key {
		case "path", "line", "column", "rule", "severity", "message":
		default:
			return fmt.Errorf("fields contains an unknown field name")
		}
		if !validLabel(value) || !jsonFormat {
			return fmt.Errorf("fields requires JSON field paths")
		}
	}
	for _, code := range p.FindingExitCodes {
		if code < 1 || code > 125 {
			return fmt.Errorf("findingExitCodes must be between 1 and 125")
		}
	}
	for _, severity := range p.BlockingSeverities {
		if !validLabel(severity) {
			return fmt.Errorf("invalid blockingSeverities entry")
		}
	}
	for _, severity := range p.NonBlockingSeverities {
		if !validLabel(severity) {
			return fmt.Errorf("invalid nonBlockingSeverities entry")
		}
		for _, blocking := range p.BlockingSeverities {
			if strings.EqualFold(severity, blocking) {
				return fmt.Errorf("severity %q cannot be both blocking and non-blocking", severity)
			}
		}
	}
	return nil
}

func fileScoped(profile LintProfile) bool {
	return profile.Scope == "files" || profile.Scope == "file"
}

func profileHeader(names map[string]bool, name string, disabled bool, command, files, runtimePaths, rootMarkers []string, timeout int) error {
	if !validLabel(name) || names[name] {
		return fmt.Errorf("profile names must be non-empty, unique identifiers")
	}
	names[name] = true
	if disabled {
		return nil
	}
	if len(command) == 0 || len(command) > 64 || !absolutePath(command[0]) {
		return fmt.Errorf("command must start with an absolute executable path")
	}
	for _, arg := range command {
		if len(arg) > 4096 || strings.ContainsRune(arg, 0) {
			return fmt.Errorf("invalid command argument")
		}
	}
	if len(files) == 0 || len(files) > 64 {
		return fmt.Errorf("files must contain between 1 and 64 globs")
	}
	if err := validateGlobs(files); err != nil {
		return fmt.Errorf("files: %w", err)
	}
	for _, directory := range runtimePaths {
		if !absolutePath(directory) {
			return fmt.Errorf("runtimePaths must contain absolute paths")
		}
	}
	for _, marker := range rootMarkers {
		if !relativePath(marker) {
			return fmt.Errorf("rootMarkers must contain relative paths")
		}
	}
	if timeout < 0 || timeout > 300 {
		return fmt.Errorf("timeoutSeconds must be between 0 and 300")
	}
	return nil
}

func validateGlobs(patterns []string) error {
	if len(patterns) > 64 {
		return fmt.Errorf("maximum 64 globs")
	}
	for _, pattern := range patterns {
		if !relativePath(pattern) {
			return fmt.Errorf("expected relative globs")
		}
		for _, segment := range strings.Split(pattern, "/") {
			if _, err := path.Match(segment, ""); err != nil {
				return fmt.Errorf("invalid glob")
			}
		}
	}
	return nil
}

func validLabel(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

func relativePath(value string) bool {
	if len(value) == 0 || len(value) > 1024 || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	return value == path.Clean(value) && value != "." && value != ".." && !strings.HasPrefix(value, "../") && !path.IsAbs(value)
}

func absolutePath(value string) bool {
	return len(value) <= 4096 && filepath.IsAbs(value) && filepath.Clean(value) == value &&
		value != string(filepath.Separator) && !strings.ContainsRune(value, 0)
}

func matches(patterns []string, file string) bool {
	parts := strings.Split(file, "/")
	for _, pattern := range patterns {
		if matchSegments(strings.Split(pattern, "/"), parts) {
			return true
		}
	}
	return false
}

func matchSegments(pattern, parts []string) bool {
	previous := make([]bool, len(parts)+1)
	previous[0] = true
	for _, segment := range pattern {
		current := make([]bool, len(parts)+1)
		if segment == "**" {
			current[0] = previous[0]
			for index := 1; index <= len(parts); index++ {
				current[index] = previous[index] || current[index-1]
			}
		} else {
			for index, part := range parts {
				matched, _ := path.Match(segment, part)
				current[index+1] = matched && previous[index]
			}
		}
		previous = current
	}
	return previous[len(parts)]
}
