package reviewpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExcludedAndSensitive(t *testing.T) {
	for _, tc := range []struct {
		name                string
		excluded, sensitive bool
	}{
		{"main.go", false, false},
		{"src/environment.go", false, false},
		{".env", true, true},
		{"config/.ENV.production", true, true},
		{"deploy/.git/config", true, true},
		{"home/.ssh/id_ed25519", true, true},
		{"home/.aws/credentials", true, true},
		{".npmrc", true, true},
		{"web/node_modules/pkg/index.js", true, false},
		{"/opt/tool/.venv/bin/python", true, false},
		{"infra/.terraform/providers", true, false},
		{"home/.cache/tool", true, false},
		{`windows\.git\config`, false, false},
	} {
		if got := Excluded(tc.name); got != tc.excluded {
			t.Errorf("Excluded(%q) = %t, want %t", tc.name, got, tc.excluded)
		}
		if got := Sensitive(tc.name); got != tc.sensitive {
			t.Errorf("Sensitive(%q) = %t, want %t", tc.name, got, tc.sensitive)
		}
	}
}

func TestHasMultipleLinks(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "file")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(file)
	if err != nil || HasMultipleLinks(info) {
		t.Fatalf("a single link was reported as shared: %v", err)
	}
	if err := os.Link(file, filepath.Join(directory, "alias")); err != nil {
		t.Fatal(err)
	}
	if info, err = os.Lstat(file); err != nil || !HasMultipleLinks(info) {
		t.Fatalf("a hard-linked file was not reported: %v", err)
	}
	if info, err = os.Lstat(directory); err != nil || HasMultipleLinks(info) {
		t.Fatalf("a directory was reported as a linked file: %v", err)
	}
}

func TestContainsDirectory(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(project, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		directory, target string
		want              bool
	}{
		{project, project, true},
		{project, filepath.Join(project, "nested"), true},
		{project, filepath.Join(project, "missing", "file"), true},
		{project, filepath.Join(alias, "nested"), true},
		{alias, filepath.Join(project, "nested"), true},
		{project, base, false},
		{filepath.Join(base, "absent"), project, false},
	} {
		got, err := ContainsDirectory(tc.directory, tc.target)
		if err != nil || got != tc.want {
			t.Errorf("ContainsDirectory(%q, %q) = %t, %v; want %t", tc.directory, tc.target, got, err, tc.want)
		}
	}

	upper := filepath.Join(base, "PROJECT")
	if _, err := os.Stat(upper); err == nil {
		if got, err := ContainsDirectory(project, filepath.Join(upper, "nested")); err != nil || !got {
			t.Errorf("a case alias escaped containment: %t, %v", got, err)
		}
	}
}
