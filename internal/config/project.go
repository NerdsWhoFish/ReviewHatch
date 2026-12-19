package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

const (
	ProjectConfigName       = ".reviewrabbit.yaml"
	legacyProjectConfigName = ".reviewhatch.yaml"
)

type Project struct {
	DefaultMode     string
	IgnoredPaths    []string
	Linters         []reviewtools.LintProfile
	LanguageServers []reviewtools.LSPProfile
	AgentReviews    []AgentReviewProfile
	WrapLines       *bool
}

type projectOverlay struct {
	Agent struct {
		DefaultMode *string `yaml:"default_mode"`
	} `yaml:"agent"`
	Inbox struct {
		WrapLines *bool `yaml:"wrap_lines"`
	} `yaml:"inbox"`
	IgnoredPaths    *[]string                  `yaml:"ignored_paths"`
	Linters         *[]reviewtools.LintProfile `yaml:"linters"`
	LanguageServers *[]reviewtools.LSPProfile  `yaml:"language_servers"`
	AgentReviews    *[]AgentReviewProfile      `yaml:"agent_reviews"`
}

func (cfg Config) Project(root string) Project {
	if project, ok := cfg.projects[root]; ok {
		return project
	}
	return Project{
		DefaultMode: cfg.Agent.DefaultMode, IgnoredPaths: cfg.IgnoredPaths,
		Linters: cfg.Linters, LanguageServers: cfg.LanguageServers, AgentReviews: cfg.AgentReviews,
		WrapLines: cfg.Inbox.WrapLines,
	}
}

func (cfg *Config) loadProjects() error {
	if err := normalizeIgnoredPaths(cfg.IgnoredPaths); err != nil {
		return err
	}
	roots := make(map[string]bool, len(cfg.TrustedProjectConfigs))
	for index, path := range cfg.TrustedProjectConfigs {
		root, err := cfg.AuthorizedRoot(path)
		if err != nil {
			return fmt.Errorf("trusted_project_configs[%d]: expected an authorized project root", index)
		}
		if roots[root] {
			return fmt.Errorf("trusted_project_configs[%d]: duplicate project root", index)
		}
		roots[root] = true
		cfg.TrustedProjectConfigs[index] = root
	}
	reviewerRoots := make(map[string]bool, len(cfg.TrustedAgentReviewConfigs))
	for index, path := range cfg.TrustedAgentReviewConfigs {
		root, err := realDirectory(path)
		if err != nil || !roots[root] {
			return fmt.Errorf("trusted_agent_review_configs[%d]: expected a root also listed in trusted_project_configs", index)
		}
		if reviewerRoots[root] {
			return fmt.Errorf("trusted_agent_review_configs[%d]: duplicate project root", index)
		}
		reviewerRoots[root] = true
		cfg.TrustedAgentReviewConfigs[index] = root
	}
	cfg.projects = make(map[string]Project, len(roots))
	for _, root := range cfg.TrustedProjectConfigs {
		project, err := loadProject(root, cfg.Project(root), reviewerRoots[root])
		if err != nil {
			return fmt.Errorf("project configuration in %s: %w", root, err)
		}
		cfg.projects[root] = project
	}
	return nil
}

func loadProject(directory string, base Project, allowAgentReviews bool) (Project, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return Project{}, err
	}
	defer func() { _ = root.Close() }()
	file, err := root.OpenFile(ProjectConfigName, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		file, err = root.OpenFile(legacyProjectConfigName, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return Project{}, errors.New("could not open project configuration as a regular file")
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || reviewpath.HasMultipleLinks(info) || info.Size() > configLimit {
		return Project{}, errors.New("project configuration must be a regular YAML file no larger than 256 KiB")
	}
	var overlay projectOverlay
	if err := decodeConfig(file, &overlay); err != nil {
		return Project{}, err
	}
	if overlay.Agent.DefaultMode != nil {
		base.DefaultMode = *overlay.Agent.DefaultMode
	}
	if base.DefaultMode != "blocking" && base.DefaultMode != "non-blocking" {
		return Project{}, errors.New("agent.default_mode: expected blocking or non-blocking")
	}
	if overlay.IgnoredPaths != nil {
		base.IgnoredPaths = *overlay.IgnoredPaths
		if err := normalizeIgnoredPaths(base.IgnoredPaths); err != nil {
			return Project{}, err
		}
	}
	if overlay.Linters != nil {
		for _, profile := range *overlay.Linters {
			if profile.GoBuildCache != "" {
				return Project{}, errors.New("goBuildCache belongs in the operator lint configuration")
			}
		}
		base.Linters = *overlay.Linters
	}
	if overlay.LanguageServers != nil {
		for _, profile := range *overlay.LanguageServers {
			if profile.GoBuildCache != "" {
				return Project{}, errors.New("goBuildCache belongs in the operator language server configuration")
			}
		}
		base.LanguageServers = *overlay.LanguageServers
	}
	if overlay.Inbox.WrapLines != nil {
		base.WrapLines = overlay.Inbox.WrapLines
	}
	if allowAgentReviews && overlay.AgentReviews != nil {
		base.AgentReviews = *overlay.AgentReviews
		if err := normalizeAgentReviews(base.AgentReviews); err != nil {
			return Project{}, err
		}
	}
	return base, reviewtools.ValidateProfiles(base.Linters, base.LanguageServers)
}

func normalizeIgnoredPaths(paths []string) error {
	for index, path := range paths {
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			path = home + path[1:]
		}
		clean := filepath.Clean(path)
		if path == "" || clean == "." || clean == string(filepath.Separator) ||
			strings.ContainsAny(path, "\\\x00\r\n") ||
			(!filepath.IsAbs(path) && !filepath.IsLocal(path)) ||
			strings.Contains("/"+filepath.ToSlash(path)+"/", "/../") {
			return fmt.Errorf("ignored_paths[%d]: expected a file or directory within a project, or an absolute path", index)
		}
		paths[index] = clean
	}
	return nil
}

// Ignores checks component boundaries and uses the target project's rules for
// a scoped edit, even when the session was launched from another project.
func (cfg Config) Ignores(workspace, target string) bool {
	name := filepath.Base(target)
	if strings.EqualFold(name, ProjectConfigName) || strings.EqualFold(name, legacyProjectConfigName) {
		return false
	}
	projectRoot := ""
	if withinDirectory(workspace, target) {
		projectRoot = workspace
	}
	for _, root := range cfg.TrustedProjects {
		if withinDirectory(root, target) && len(root) > len(projectRoot) {
			projectRoot = root
		}
	}
	for root := range cfg.projects {
		if withinDirectory(root, target) && len(root) > len(projectRoot) {
			projectRoot = root
		}
	}
	if projectRoot == "" {
		projectRoot = workspace
	}
	for _, ignored := range cfg.Project(projectRoot).IgnoredPaths {
		if !filepath.IsAbs(ignored) {
			ignored = filepath.Join(projectRoot, ignored)
		}
		if withinDirectory(ignored, target) {
			return true
		}
	}
	return false
}
