package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func (r reviewRuntime) checkEditLSP(ctx context.Context, session review.Session, item review.Review) ([]review.Finding, error) {
	revision, err := toRevision(r.cfg, session, item)
	if err != nil {
		return nil, reviewtools.CheckFailure("workspace authorization", err)
	}
	projects := []reviewtools.Revision{revision}
	if revision.FilesOnly {
		projects, err = scopedProjects(r.cfg, session.Root, revision)
		if err != nil {
			return nil, reviewtools.CheckFailure("language server workspace", err)
		}
	}

	var findings []review.Finding
	for i, project := range projects {
		profiles := r.cfg.Project(project.Root).LanguageServers
		var paths []string
		for _, file := range project.Files {
			if file.After != nil && reviewtools.HasLanguageServer(profiles, file.Path) {
				paths = append(paths, file.Path)
			}
		}
		if len(paths) == 0 {
			continue
		}
		snapshot, err := r.editLanguageSnapshot(ctx, session, item, project, profiles, i)
		if err != nil {
			return findings, reviewtools.CheckFailure("language server workspace", err)
		}
		results, err := r.navigator.CheckProject(ctx, snapshot, paths, project.Root, project.ToolCache, profiles)
		for _, result := range results {
			finding := review.Finding(result)
			if item.Scope != "" {
				path, pathErr := filepath.Rel(revision.Root, filepath.Join(project.Root, result.Path))
				if pathErr != nil || !filepath.IsLocal(path) {
					return nil, reviewtools.CheckFailure("language server workspace", errors.New("diagnostic is outside the review"))
				}
				finding.Path = filepath.ToSlash(path)
			}
			findings = append(findings, finding)
		}
		if len(findings) > 2048 {
			return nil, reviewtools.CheckFailure("language server diagnostics", errors.New("findings exceed the review limit"))
		}
		if err != nil || slices.ContainsFunc(results, func(finding reviewtools.Finding) bool { return finding.Blocking }) {
			return findings, err
		}
	}
	return findings, nil
}

func (r reviewRuntime) editLanguageSnapshot(ctx context.Context, session review.Session, item review.Review, project reviewtools.Revision, profiles []reviewtools.LSPProfile, index int) (*reviewtools.Snapshot, error) {
	if item.Scope == "" {
		return r.authorizedSnapshot(session, item)
	}
	if project.FilesOnly {
		return nil, reviewtools.ErrNavigationContext
	}
	// A native cross-workspace proposal stores only changed documents in its
	// review snapshot. Scope full project inputs to this check and review ID.
	directory := filepath.Join(r.snapshotPath(item), "lsp-project-"+strconv.Itoa(index))
	return reviewtools.CaptureForReview(ctx, directory, project, profiles)
}
