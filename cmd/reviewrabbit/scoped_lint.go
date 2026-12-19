package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func scopedProjects(cfg config.Config, workspace string, revision reviewtools.Revision) ([]reviewtools.Revision, error) {
	projects := cfg
	// Trusting all directories covers worktrees; bare parents are no project.
	projects.Agent.ReviewGitWorktrees = cfg.Agent.ReviewGitWorktrees || cfg.Agent.TrustAllDirectories
	projects.Agent.TrustAllDirectories = false
	groups := make(map[string]reviewtools.Revision)
	var roots []string
	for _, file := range revision.Files {
		target := filepath.Join(revision.Root, file.Path)
		parent := filepath.Dir(target)
		for {
			info, err := os.Lstat(parent)
			if err == nil && info.IsDir() {
				break
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, errors.New("cannot locate scoped workspace")
			}
			parent = filepath.Dir(parent)
		}
		root, err := projects.WorkingRoot(parent)
		standalone := err != nil || !reviewtools.FullWorkspaceAllowed(root)
		if !standalone {
			containsData, err := reviewpath.ContainsDirectory(root, cfg.DataDir)
			if err != nil {
				return nil, err
			}
			standalone = containsData
		}
		if standalone {
			root = parent
			if rel, err := filepath.Rel(workspace, target); err == nil && filepath.IsLocal(rel) && reviewtools.FullWorkspaceAllowed(workspace) {
				root = workspace
			}
		}
		relative, err := filepath.Rel(root, target)
		if err != nil || !filepath.IsLocal(relative) {
			return nil, errors.New("scoped file is outside its workspace")
		}
		file.Path = filepath.ToSlash(relative)
		group, exists := groups[root]
		if !exists {
			group = reviewtools.Revision{Root: root, FilesOnly: standalone, LiveLint: revision.LiveLint, ToolCache: revision.ToolCache}
			roots = append(roots, root)
		}
		group.Files = append(group.Files, file)
		groups[root] = group
	}
	slices.Sort(roots)
	result := make([]reviewtools.Revision, 0, len(roots))
	for _, root := range roots {
		result = append(result, groups[root])
	}
	return result, nil
}

func lintScopedEdit(ctx context.Context, cfg config.Config, workspace string, revision reviewtools.Revision) ([]reviewtools.Finding, error) {
	projects, err := scopedProjects(cfg, workspace, revision)
	if err != nil {
		return nil, err
	}
	var findings []reviewtools.Finding
	for _, project := range projects {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		results, err := reviewtools.LintScopedProject(ctx, project, cfg.Project(project.Root).Linters)
		if err != nil {
			return nil, err
		}
		for _, finding := range results {
			if finding.Path != "" {
				path, err := filepath.Rel(revision.Root, filepath.Join(project.Root, finding.Path))
				if err != nil || !filepath.IsLocal(path) {
					return nil, errors.New("lint finding is outside the review")
				}
				finding.Path = filepath.ToSlash(path)
			}
			findings = append(findings, finding)
			if len(findings) > 2048 {
				return nil, errors.New("lint findings exceed the review limit")
			}
		}
	}
	return findings, nil
}
