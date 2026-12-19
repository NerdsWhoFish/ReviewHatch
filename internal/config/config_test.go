package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigPathPreservesLegacyState(t *testing.T) {
	home := t.TempDir()
	current := filepath.Join(home, ".config", "reviewrabbit", "reviewrabbit.yaml")
	legacy := filepath.Join(home, ".config", "reviewhatch", "reviewhatch.yaml")
	assertPath := func(want string) {
		t.Helper()
		got, err := defaultConfigPath(home)
		if err != nil || got != want {
			t.Fatalf("defaultConfigPath = %q, %v; want %q", got, err, want)
		}
	}
	assertPath(current)
	if err := os.MkdirAll(filepath.Join(filepath.Dir(legacy), "data"), 0700); err != nil {
		t.Fatal(err)
	}
	assertPath(legacy)
	cfg, err := Load(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(legacy), "data", "agent.sock"); cfg.Agent.Socket != want {
		t.Fatalf("agent socket = %q; want %q", cfg.Agent.Socket, want)
	}
	if _, err := Init(current); err != nil {
		t.Fatal(err)
	}
	assertPath(current)
}

func TestCurrentEnvironmentOverridesLegacy(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "30001")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	t.Setenv("REVIEWRABBIT_PORT", "30002")
	t.Setenv("REVIEWRABBIT_OTLP_ENDPOINT", "")
	cfg, err := Load(filepath.Join(t.TempDir(), "operator.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen.Port != "30002" || cfg.Telemetry.Endpoint != "" {
		t.Fatalf("current overrides not applied: listen=%+v telemetry=%+v", cfg.Listen, cfg.Telemetry)
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "")
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen.Address != "127.0.0.1" || cfg.Listen.Port != "41871" || cfg.Agent.DefaultMode != "blocking" || cfg.Remote.Socket != "" {
		t.Fatalf("unexpected config defaults: %+v", cfg)
	}
	if cfg.Inbox.SelectedTheme().Base != "dracula" || cfg.Inbox.ReviewSound != nil {
		t.Fatalf("unexpected Inbox appearance defaults: %+v", cfg.Inbox)
	}
	if cfg.Agent.Socket != filepath.Join(dir, "data", "agent.sock") || cfg.PromptsDir != filepath.Join(dir, "prompts") {
		t.Fatalf("unexpected runtime paths: %+v", cfg)
	}
}

func TestLoadInboxAppearance(t *testing.T) {
	path := filepath.Join(t.TempDir(), fileName)
	writeConfig(t, path, `inbox:
  review_sound: false
  theme: night-shift
  themes:
    night-shift:
      base: alucard
      colors:
        background: '#F8F2DA'
        accent_text: '#FFFBEB'
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	theme := cfg.Inbox.SelectedTheme()
	if cfg.Inbox.ReviewSound == nil || *cfg.Inbox.ReviewSound ||
		theme.Base != "alucard" || theme.Colors["background"] != "#F8F2DA" {
		t.Fatalf("unexpected Inbox appearance: %+v", cfg.Inbox)
	}
}

func TestLoadIPv4WildcardAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), fileName)
	writeConfig(t, path, "listen:\n  address: 0.0.0.0\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen.Address != "0.0.0.0" {
		t.Fatalf("listen.address = %q, want 0.0.0.0", cfg.Listen.Address)
	}
}

func TestLoadProfilesAndEnvironmentOverrides(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "34567")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	writeConfig(t, path, `listen:
  address: 192.168.1.20
  port: 77
telemetry:
  endpoint: https://other.example/v1
agent:
  default_mode: non-blocking
remote:
  origin: https://review.lan:8443/
inbox:
  recent_activity_limit: 0
linters:
  - name: example
    command: [/usr/bin/true]
    files: ["**/*.go"]
language_servers:
  - name: go
    languageId: go
    command: [/usr/bin/true]
    files: ["**/*.go"]
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen.Address != "192.168.1.20" || cfg.Listen.Port != "34567" || cfg.Telemetry.Endpoint != "http://127.0.0.1:4318" ||
		cfg.Agent.DefaultMode != "non-blocking" || cfg.Remote.Origin != "https://review.lan:8443" ||
		cfg.Inbox.RecentActivityLimit == nil || *cfg.Inbox.RecentActivityLimit != 0 ||
		cfg.Remote.Socket != filepath.Join(dir, "data", "browser.sock") ||
		len(cfg.Linters) != 1 || cfg.Linters[0].Name != "example" ||
		len(cfg.LanguageServers) != 1 || cfg.LanguageServers[0].LanguageID != "go" {
		t.Fatalf("config did not apply preferences: %+v", cfg)
	}
}

func TestRemoteOriginMatchesBrowserForm(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "")
	for configured, want := range map[string]string{
		"https://Review.LAN/":        "https://review.lan",
		"HTTPS://review.lan:443":     "https://review.lan",
		"https://review.lan:8443":    "https://review.lan:8443",
		"https://[FD00::1]:443/":     "https://[fd00::1]",
		"https://[fd00::1]:8443":     "https://[fd00::1]:8443",
		"https://remote-agents.lan/": "https://remote-agents.lan",
	} {
		path := filepath.Join(t.TempDir(), fileName)
		writeConfig(t, path, "remote:\n  origin: "+configured+"\n")
		cfg, err := Load(path)
		if err != nil || cfg.Remote.Origin != want {
			t.Errorf("%s: got %q, want %q (%v)", configured, cfg.Remote.Origin, want, err)
		}
	}
}

func TestLoadRejectsInvalidConfigWithoutEchoingValues(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "")
	cases := map[string]struct {
		body     string
		location string
	}{
		"unknown":   {"listen:\n  private-secret: text\n", "line 2"},
		"duplicate": {"listen:\n  port: 42\n  port: 88\n", "line 3"},
		"value":     {"listen:\n  port: [private-secret]\n", "line 2"},
		"port":      {"listen:\n  port: private-secret\n", "listen.port"},
		"hostname":  {"listen:\n  address: private-secret\n", "listen.address"},
		"wildcard":  {"listen:\n  address: '::'\n", "listen.address"},
		"public-ip": {"listen:\n  address: 8.8.8.8\n", "listen.address"},
		"limit-low": {"inbox:\n  recent_activity_limit: -1\n", "inbox.recent_activity_limit"},
		"limit-big": {"inbox:\n  recent_activity_limit: 1001\n", "inbox.recent_activity_limit"},
		"keep-low":  {"inbox:\n  history_retention_days: -1\n", "inbox.history_retention_days"},
		"keep-big":  {"inbox:\n  history_retention_days: 3651\n", "inbox.history_retention_days"},
		"origin":    {"remote:\n  origin: https://private-secret@host/\n", "remote.origin"},
		"profile":   {"linters:\n  - name: lint\n    command: [private-secret]\n    files: ['*.go']\n", "linters"},
		"document":  {"listen: {}\n---\nlisten: {}\n", "one YAML document"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fileName)
			writeConfig(t, path, tc.body)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.location) || strings.Contains(err.Error(), "private-secret") {
				t.Fatalf("configuration error did not identify the entry safely: %v", err)
			}
		})
	}
}

func TestAuthorizedRootRequiresExactCanonicalMatch(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "")
	project := t.TempDir()
	worktree := filepath.Join(project, "another")
	if err := os.Mkdir(worktree, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), fileName)
	writeConfig(t, path, "trusted_projects:\n  - "+project+"\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	if root, err := cfg.AuthorizedRoot(link); err != nil || root != cfg.TrustedProjects[0] {
		t.Fatalf("approved root alias returned %q, %v", root, err)
	}
	if _, err := cfg.AuthorizedRoot(worktree); err == nil {
		t.Fatal("an unrelated nested project was implicitly trusted")
	}
}

func writeConfig(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
