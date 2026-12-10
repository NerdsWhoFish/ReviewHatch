package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectUnsafeThemeConfiguration(t *testing.T) {
	cases := map[string]string{
		"unknown":        "inbox:\n  theme: private-theme\n",
		"reserved":       "inbox:\n  themes:\n    dracula:\n      base: alucard\n",
		"unsafe color":   "inbox:\n  themes:\n    night:\n      base: dracula\n      colors: {background: 'url(https://private-theme.invalid)'}\n",
		"unexpected key": "inbox:\n  themes:\n    night:\n      base: dracula\n      colors: {private-theme: '#123456'}\n",
	}
	for name, contents := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fileName)
			writeConfig(t, path, contents)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), "inbox.theme") || strings.Contains(err.Error(), "private-theme") {
				t.Fatalf("theme validation did not identify the config path safely: %v", err)
			}
		})
	}
}
