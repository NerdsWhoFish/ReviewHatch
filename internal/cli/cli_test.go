package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	urfavecli "github.com/urfave/cli/v3"
)

func TestBareStartAndInjectedCommandUseConfig(t *testing.T) {
	t.Setenv("REVIEWHATCH_PORT", "31415")
	t.Setenv("REVIEWHATCH_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	path := filepath.Join(t.TempDir(), "reviewhatch.yaml")
	var calls int
	read := func(cfg config.Config) error {
		calls++
		if cfg.Listen.Port != "31415" || cfg.Telemetry.Endpoint != "http://127.0.0.1:4318" ||
			cfg.PromptsDir != filepath.Join(filepath.Dir(path), "prompts") {
			t.Fatalf("config overrides did not reach the action: %+v", cfg)
		}
		return nil
	}
	serve := func(_ context.Context, cfg config.Config) error { return read(cfg) }
	agent := &urfavecli.Command{Name: "agent", Action: func(_ context.Context, cmd *urfavecli.Command) error {
		cfg, err := LoadConfig(cmd)
		if err != nil {
			return err
		}
		return read(cfg)
	}}
	if err := New(serve).Run(t.Context(), []string{"reviewhatch", "--config", path}); err != nil {
		t.Fatal(err)
	}
	if err := New(serve, agent).Run(t.Context(), []string{"reviewhatch", "--config", path, "agent"}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("actions invoked %d times, want 2", calls)
	}
}

func TestSetupPreservesConfigAndPrompts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reviewhatch.yaml")
	prompt := filepath.Join(filepath.Dir(path), "prompts", "linter-issue.md")
	run := func(command ...string) {
		t.Helper()
		cmd := New(func(context.Context, config.Config) error {
			t.Fatal("setup or validation launched a server")
			return nil
		})
		cmd.Writer = &bytes.Buffer{}
		if err := cmd.Run(t.Context(), append([]string{"reviewhatch", "--config", path}, command...)); err != nil {
			t.Fatal(err)
		}
	}
	run("setup")
	run("config", "check")
	for file, contents := range map[string]string{path: "# operator config\n", prompt: "# custom lint prompt\n"} {
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("setup")
	for file, expected := range map[string]string{path: "# operator config\n", prompt: "# custom lint prompt\n"} {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != expected {
			t.Fatalf("setup overwrote edited file: %q, %v", data, err)
		}
	}
}

func TestHelpListsSetupAndIntegration(t *testing.T) {
	var output bytes.Buffer
	cmd := New(func(context.Context, config.Config) error {
		t.Fatal("help launched a server")
		return nil
	}, &urfavecli.Command{Name: "agent", Usage: "Connect agent hooks"})
	cmd.Writer = &output
	if err := cmd.Run(t.Context(), []string{"reviewhatch", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"setup", "config", "agent", "Connect agent hooks"} {
		if !strings.Contains(output.String(), term) {
			t.Fatalf("help is missing %q: %s", term, &output)
		}
	}
}
