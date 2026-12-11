package config

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

type GitHub struct {
	TrustedRepositories []string `yaml:"trusted_repositories"`
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?/[A-Za-z0-9_.-]{1,100}$`)

func (cfg GitHub) validate() error {
	for _, name := range cfg.TrustedRepositories {
		_, repository, _ := strings.Cut(name, "/")
		if !repositoryName.MatchString(name) || repository == "." || repository == ".." {
			return errors.New("github.trusted_repositories: expected exact owner/repository names")
		}
	}
	return nil
}

func (cfg GitHub) AllowsPrivate(owner, repository string) bool {
	name := owner + "/" + repository
	return slices.ContainsFunc(cfg.TrustedRepositories, func(trusted string) bool {
		return strings.EqualFold(trusted, name)
	})
}
