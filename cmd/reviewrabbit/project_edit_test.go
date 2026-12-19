package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
)

func TestIgnoredNativeEditSkipsBrokerAndBaseline(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(t.TempDir(), "reviewhatch.yaml")
	body := fmt.Sprintf("trusted_projects: [%q]\nignored_paths: [.plans]\n", root)
	if err := os.WriteFile(conf, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	ignored := filepath.Join(root, ".plans")
	if err := os.Mkdir(ignored, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ignored, "artifact"), []byte{0}, 0600); err != nil {
		t.Fatal(err)
	}
	event := agenthook.Event{
		Host: agenthook.Codex, Name: agenthook.PreToolUse, CWD: root, ToolName: "apply_patch",
	}
	const skipped = "*** Delete File: .plans/artifact\n"
	event.ToolInput, _ = json.Marshal(map[string]string{"command": "*** Begin Patch\n" + skipped + "*** End Patch"})
	response, err := handleHook(t.Context(), cfg, event)
	if err != nil || response.Deny {
		t.Fatalf("ignored edit reached broker or preview: %+v (%v)", response, err)
	}
	event.ToolInput, _ = json.Marshal(map[string]string{
		"command": "*** Begin Patch\n" + skipped + "*** Add File: .plans-extra.txt\n+included\n*** End Patch",
	})
	prepared, err := prepareHookFiles(cfg, event, root)
	if err != nil || len(prepared.files) != 1 || prepared.files[0].Path != ".plans-extra.txt" || !prepared.partial {
		t.Fatalf("mixed edit did not keep just the reviewed file and mark the preview partial: %+v (%v)", prepared, err)
	}
}
