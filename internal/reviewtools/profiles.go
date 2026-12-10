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
	RootMarkers        []string          `yaml:"rootMarkers"`
	TimeoutSeconds     int               `yaml:"timeoutSeconds"`
	Disabled           bool              `yaml:"disabled"`
	Scope              string            `yaml:"scope"`
	Format             string            `yaml:"format"`
	FindingsPath       string            `yaml:"findingsPath"`
	Fields             map[string]string `yaml:"fields"`
	ConfigFiles        []string          `yaml:"configFiles"`
	BlockingSeverities []string          `yaml:"blockingSeverities"`
	FindingExitCodes   []int             `yaml:"findingExitCodes"`
}

type LSPProfile struct {
	Name                  string         `yaml:"name"`
	Command               []string       `yaml:"command"`
	Files                 []string       `yaml:"files"`
	RuntimePaths          []string       `yaml:"runtimePaths"`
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
	for _, p := range lints {
		if err := profileHeader(names, p.Name, p.Disabled, p.Command, p.Files, p.RuntimePaths, p.RootMarkers, p.TimeoutSeconds); err != nil {
			return fmt.Errorf("linters profile %q: %w", p.Name, err)
		}
		if p.Disabled {
			continue
		}
		if err := lintOptions(p); err != nil {
			return fmt.Errorf("linters profile %q: %w", p.Name, err)
		}
	}
	clear(names)
	for _, p := range servers {
		if err := profileHeader(names, p.Name, p.Disabled, p.Command, p.Files, p.RuntimePaths, p.RootMarkers, p.TimeoutSeconds); err != nil {
			return fmt.Errorf("languageServers profile %q: %w", p.Name, err)
		}
		if !p.Disabled && !validLabel(p.LanguageID) {
			return fmt.Errorf("languageServers profile %q: invalid languageId", p.Name)
		}
	}
	return nil
}

func lintOptions(p LintProfile) error {
	switch p.Scope {
	case "", "project", "files":
	default:
		return fmt.Errorf("scope must be project or files")
	}
	switch p.Format {
	case "", "json", "sarif", "eslint":
	default:
		return fmt.Errorf("format must be json, sarif, or eslint")
	}
	for _, name := range p.ConfigFiles {
		if !relativePath(name) {
			return fmt.Errorf("configFiles must contain relative paths")
		}
	}
	if p.FindingsPath != "" && (!validLabel(p.FindingsPath) || p.Format == "sarif" || p.Format == "eslint") {
		return fmt.Errorf("findingsPath requires a JSON field path")
	}
	for key, value := range p.Fields {
		switch key {
		case "path", "line", "column", "rule", "severity", "message":
		default:
			return fmt.Errorf("fields contains an unknown field name")
		}
		if !validLabel(value) || p.Format == "eslint" || p.Format == "sarif" {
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
	return nil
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
	for _, pattern := range files {
		if !relativePath(pattern) {
			return fmt.Errorf("files must contain relative globs")
		}
		for _, segment := range strings.Split(pattern, "/") {
			if _, err := path.Match(segment, ""); err != nil {
				return fmt.Errorf("invalid files glob")
			}
		}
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
