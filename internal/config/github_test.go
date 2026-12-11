package config

import "testing"

func TestPrivateGitHubRepositoryAuthorization(t *testing.T) {
	cfg := GitHub{TrustedRepositories: []string{"My-Team/private-tools"}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	if !cfg.AllowsPrivate("my-team", "PRIVATE-TOOLS") {
		t.Fatal("a trusted repository was denied")
	}
	if cfg.AllowsPrivate("my-team", "private-tools-other") || (GitHub{}).AllowsPrivate("my-team", "private-tools") {
		t.Fatal("an unlisted private repository was allowed")
	}
	for _, name := range []string{"my-team/*", "my-team/..", "https://github.com/my-team/repo", "my-team/repo/child"} {
		if err := (GitHub{TrustedRepositories: []string{name}}).validate(); err == nil {
			t.Errorf("invalid repository name accepted: %q", name)
		}
	}
}
