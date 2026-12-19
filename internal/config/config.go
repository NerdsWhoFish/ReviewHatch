package config

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/brand"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/browsertelemetry"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
	"go.yaml.in/yaml/v3"
)

const (
	fileName       = "reviewrabbit.yaml"
	legacyFileName = "reviewhatch.yaml"
	configLimit    = 256 << 10
)

type Listen struct {
	Address string `yaml:"address"`
	Port    string `yaml:"port"`
}

type Telemetry struct {
	Endpoint           string `yaml:"endpoint"`
	BrowserEndpoint    string `yaml:"browser_endpoint"`
	BrowserOrigin      string `yaml:"browser_origin"`
	BrowserEnvironment string `yaml:"browser_environment"`
}

type Agent struct {
	Socket              string `yaml:"socket"`
	DefaultMode         string `yaml:"default_mode"`
	CodexSocket         string `yaml:"codex_socket"`
	ReviewGitWorktrees  bool   `yaml:"review_git_worktrees"`
	TrustAllDirectories bool   `yaml:"trust_all_directories"`
}

type Remote struct {
	Origin string `yaml:"origin"`
	Socket string `yaml:"socket"`
}

type Inbox struct {
	RecentActivityLimit  *int             `yaml:"recent_activity_limit"`
	HistoryRetentionDays *int             `yaml:"history_retention_days"`
	ReviewSound          *bool            `yaml:"review_sound"`
	WrapLines            *bool            `yaml:"wrap_lines"`
	AutoOpen             *bool            `yaml:"auto_open"`
	Theme                string           `yaml:"theme"`
	Themes               map[string]Theme `yaml:"themes"`
}

type Config struct {
	Listen                    Listen                    `yaml:"listen"`
	Telemetry                 Telemetry                 `yaml:"telemetry"`
	Agent                     Agent                     `yaml:"agent"`
	Remote                    Remote                    `yaml:"remote"`
	Inbox                     Inbox                     `yaml:"inbox"`
	GitHub                    GitHub                    `yaml:"github"`
	TrustedProjects           []string                  `yaml:"trusted_projects"`
	TrustedProjectConfigs     []string                  `yaml:"trusted_project_configs"`
	TrustedAgentReviewConfigs []string                  `yaml:"trusted_agent_review_configs"`
	AgentReviews              []AgentReviewProfile      `yaml:"agent_reviews"`
	IgnoredPaths              []string                  `yaml:"ignored_paths"`
	Linters                   []reviewtools.LintProfile `yaml:"linters"`
	LanguageServers           []reviewtools.LSPProfile  `yaml:"language_servers"`

	DataDir    string `yaml:"-"`
	PromptsDir string `yaml:"-"`
	projects   map[string]Project
}

//go:embed defaults/reviewrabbit.yaml
var configFiles embed.FS

func configPath(path string) (string, error) {
	if path != "" {
		return filepath.Abs(path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return defaultConfigPath(home)
}

func defaultConfigPath(home string) (string, error) {
	base := filepath.Join(home, ".config")
	current := filepath.Join(base, "reviewrabbit", fileName)
	if _, err := os.Lstat(current); !errors.Is(err, fs.ErrNotExist) {
		return current, err
	}
	legacy := filepath.Join(base, "reviewhatch")
	info, err := os.Stat(legacy)
	if err == nil && info.IsDir() {
		return filepath.Join(legacy, legacyFileName), nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return current, nil
}

// Init creates the configuration file only if absent and returns its directory.
// It leaves validation to Load so even an invalid user file is preserved.
func Init(path string) (string, error) {
	path, err := configPath(path)
	if err != nil {
		return "", err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	body, err := configFiles.ReadFile("defaults/" + fileName)
	if err != nil {
		return "", err
	}
	name := filepath.Base(path)
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return directory, nil
	}
	if err != nil {
		return "", err
	}
	_, err = file.Write(body)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(err, root.Remove(name))
	}
	return directory, nil
}

func Load(path string) (Config, error) {
	path, err := configPath(path)
	if err != nil {
		return Config{}, err
	}
	base := filepath.Dir(path)
	cfg := Config{
		Listen:     Listen{Address: "127.0.0.1", Port: "41871"},
		Agent:      Agent{DefaultMode: "blocking"},
		Inbox:      Inbox{Theme: "dracula"},
		DataDir:    filepath.Join(base, "data"),
		PromptsDir: filepath.Join(base, "prompts"),
	}
	if err := decodeFile(path, &cfg); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	if port, ok := brand.LookupEnv("PORT"); ok && port != "" {
		cfg.Listen.Port = port
	}
	if endpoint, ok := brand.LookupEnv("OTLP_ENDPOINT"); ok {
		cfg.Telemetry.Endpoint = endpoint
	}
	if cfg.Agent.Socket == "" {
		cfg.Agent.Socket = filepath.Join(cfg.DataDir, "agent.sock")
	}
	if cfg.Remote.Origin != "" && cfg.Remote.Socket == "" {
		cfg.Remote.Socket = filepath.Join(cfg.DataDir, "browser.sock")
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.loadProjects(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func decodeFile(path string, cfg *Config) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > configLimit {
		return errors.New("configuration must be a regular YAML file no larger than 256 KiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return decodeConfig(file, cfg)
}

func decodeConfig(file io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(file, configLimit+1))
	if err != nil || len(data) > configLimit {
		return errors.New("could not read configuration within size limit")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return yamlError(err)
	}
	var next yaml.Node
	if err := decoder.Decode(&next); !errors.Is(err, io.EOF) {
		if err != nil {
			return yamlError(err)
		}
		return errors.New("expected one YAML document")
	}
	return nil
}

var yamlLine = regexp.MustCompile(`\bline ([0-9]+)\b`)

func yamlError(err error) error {
	if parts := yamlLine.FindStringSubmatch(err.Error()); len(parts) != 0 {
		return fmt.Errorf("line %s: invalid YAML value, unknown field, or duplicate key", parts[1])
	}
	return errors.New("invalid YAML configuration")
}

func (cfg *Config) validate() error {
	ip, err := netip.ParseAddr(cfg.Listen.Address)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || (!ip.IsLoopback() && !ip.IsPrivate() && ip != netip.IPv4Unspecified()) {
		return errors.New("listen.address: expected a loopback or private IP address, or 0.0.0.0")
	}
	cfg.Listen.Address = ip.String()
	if _, err := strconv.ParseUint(cfg.Listen.Port, 10, 16); err != nil {
		return errors.New("listen.port: expected a number from 0 to 65535")
	}
	if cfg.Telemetry.Endpoint != "" && !validURL(cfg.Telemetry.Endpoint, false) {
		return errors.New("telemetry.endpoint: expected an HTTP or HTTPS URL without credentials, query, or fragment")
	}
	if _, err := browsertelemetry.New(browsertelemetry.Config{URL: cfg.Telemetry.BrowserEndpoint, Origin: cfg.Telemetry.BrowserOrigin}); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	if cfg.Agent.CodexSocket != "" && !absolutePath(cfg.Agent.CodexSocket) {
		return errors.New("agent.codex_socket: expected an absolute socket path")
	}
	if cfg.Agent.DefaultMode != "blocking" && cfg.Agent.DefaultMode != "non-blocking" {
		return errors.New("agent.default_mode: expected blocking or non-blocking")
	}
	if !absolutePath(cfg.Agent.Socket) {
		return errors.New("agent.socket: expected an absolute socket path")
	}
	if limit := cfg.Inbox.RecentActivityLimit; limit != nil && (*limit < 0 || *limit > 1000) {
		return errors.New("inbox.recent_activity_limit: expected an integer from 0 to 1000")
	}
	if days := cfg.Inbox.HistoryRetentionDays; days != nil && (*days < 0 || *days > 3650) {
		return errors.New("inbox.history_retention_days: expected an integer from 0 to 3650")
	}
	if err := cfg.Inbox.validateThemes(); err != nil {
		return err
	}
	if err := cfg.validateRemote(); err != nil {
		return err
	}
	if err := cfg.validateProjects(); err != nil {
		return err
	}
	if err := normalizeAgentReviews(cfg.AgentReviews); err != nil {
		return err
	}
	if err := cfg.GitHub.validate(); err != nil {
		return err
	}
	return reviewtools.ValidateProfiles(cfg.Linters, cfg.LanguageServers)
}

func (cfg *Config) validateRemote() error {
	if cfg.Remote.Origin == "" {
		if cfg.Remote.Socket != "" {
			return errors.New("remote.socket: requires remote.origin")
		}
		return nil
	}
	if !validURL(cfg.Remote.Origin, true) {
		return errors.New("remote.origin: expected an HTTPS origin without credentials, path, query, or fragment")
	}
	// Browsers send a lowercase host and omit the default port in Host and
	// Origin, so compare against that canonical form.
	parsed, _ := url.Parse(cfg.Remote.Origin)
	host := strings.ToLower(parsed.Host)
	if port := parsed.Port(); port == "443" {
		host = strings.ToLower(parsed.Hostname())
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	cfg.Remote.Origin = "https://" + host
	if !absolutePath(cfg.Remote.Socket) || cfg.Remote.Socket == cfg.Agent.Socket {
		return errors.New("remote.socket: expected an absolute path distinct from agent.socket")
	}
	return nil
}

func validURL(value string, origin bool) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(value, "#") {
		return false
	}
	if origin {
		return parsed.Scheme == "https" && (parsed.Path == "" || parsed.Path == "/") && parsed.RawPath == ""
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

func (cfg *Config) validateProjects() error {
	seen := make(map[string]bool, len(cfg.TrustedProjects))
	for index, path := range cfg.TrustedProjects {
		root, err := realDirectory(path)
		if err != nil {
			return fmt.Errorf("trusted_projects[%d]: expected an existing absolute project directory", index)
		}
		if seen[root] {
			return fmt.Errorf("trusted_projects[%d]: duplicate project root", index)
		}
		seen[root] = true
		cfg.TrustedProjects[index] = root
	}
	return nil
}

func absolutePath(path string) bool {
	return filepath.IsAbs(path) && path == filepath.Clean(path) && path != string(filepath.Separator) && !strings.ContainsRune(path, 0)
}

func realDirectory(path string) (string, error) {
	if !absolutePath(path) {
		return "", errors.New("expected an absolute directory")
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil || !absolutePath(root) {
		return "", errors.New("could not resolve the directory")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", errors.New("expected an existing directory")
	}
	return root, nil
}

// AuthorizedRoot resolves a review root under the operator's configured scope.
func (cfg Config) AuthorizedRoot(path string) (string, error) {
	root, err := realDirectory(path)
	if err == nil {
		if cfg.Agent.TrustAllDirectories {
			return root, nil
		}
		for _, allowed := range cfg.TrustedProjects {
			if allowed == root {
				return root, nil
			}
		}
		if cfg.Agent.ReviewGitWorktrees {
			if worktree, err := gitWorktreeRoot(root); err == nil && worktree == root {
				return root, nil
			}
		}
	}
	return "", errors.New("project root is not listed in trusted_projects")
}
