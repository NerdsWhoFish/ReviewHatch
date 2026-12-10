package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NerdsWhoFish/ReviewHatch/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
	"github.com/NerdsWhoFish/ReviewHatch/internal/reviewtools"
)

const (
	homeScope = "home"
	hostScope = "host"
)

func prepareHookFiles(cfg config.Config, event agenthook.Event, root string) ([]agenthook.File, string, error) {
	if reviewtools.FullWorkspaceAllowed(root) {
		files, err := event.Prepare(root)
		if !errors.Is(err, agenthook.ErrOutsideRoot) {
			return files, "", err
		}
	}
	authorize := func(path string) error { return authorizeScopedPath(cfg, path) }
	for _, scope := range []string{homeScope, hostScope} {
		target, err := reviewScopeRoot(root, scope)
		if err != nil {
			continue
		}
		files, err := event.PrepareScoped(target, authorize)
		if !errors.Is(err, agenthook.ErrOutsideRoot) {
			return files, scope, err
		}
	}
	return nil, "", agenthook.ErrOutsideRoot
}

func reviewScopeRoot(workspace, scope string) (string, error) {
	switch scope {
	case "":
		return workspace, nil
	case homeScope:
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", review.ErrForbidden
		}
		return filepath.EvalSymlinks(home)
	case hostScope:
		return string(filepath.Separator), nil
	default:
		return "", review.ErrForbidden
	}
}

func authorizedScopedFiles(cfg config.Config, scope string, files []review.File) bool {
	root, err := reviewScopeRoot("", scope)
	if err != nil || root == "" {
		return false
	}
	for _, file := range files {
		if !filepath.IsLocal(file.Path) || authorizeScopedPath(cfg, filepath.Join(root, file.Path)) != nil {
			return false
		}
	}
	return true
}

func authorizeScopedPath(cfg config.Config, path string) error {
	if relative, err := filepath.Rel(cfg.DataDir, path); err == nil && filepath.IsLocal(relative) {
		return review.ErrForbidden
	}
	for parent := filepath.Dir(path); parent != string(filepath.Separator); parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return review.ErrForbidden
		}
		if cfg.Agent.TrustAllDirectories {
			_, err = cfg.AuthorizedRoot(parent)
		} else {
			_, err = cfg.WorkingRoot(parent)
		}
		if err == nil {
			return nil
		}
		break
	}
	return review.ErrForbidden
}
