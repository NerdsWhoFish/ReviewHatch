package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

const (
	homeScope = "home"
	hostScope = "host"
)

type nativeEditPreview struct {
	files   []agenthook.File
	scope   string
	partial bool
}

func prepareHookFiles(cfg config.Config, event agenthook.Event, root string) (nativeEditPreview, error) {
	ignore := func(path string) bool { return cfg.Ignores(root, path) }
	preview := func(target, scope string, authorize func(string) error) (nativeEditPreview, error) {
		files, omitted, err := event.PrepareFiltered(target, authorize, ignore)
		return nativeEditPreview{files: files, scope: scope, partial: omitted}, err
	}
	if reviewtools.FullWorkspaceAllowed(root) {
		prepared, err := preview(root, "", func(path string) error { return allowedReviewPath(cfg, path) })
		if !errors.Is(err, agenthook.ErrOutsideRoot) {
			return prepared, err
		}
	}
	authorize := func(path string) error {
		if ignore(path) {
			return allowedReviewPath(cfg, path)
		}
		return authorizeScopedPath(cfg, path)
	}
	for _, scope := range []string{homeScope, hostScope} {
		target, err := reviewScopeRoot(root, scope)
		if err != nil {
			continue
		}
		prepared, err := preview(target, scope, authorize)
		if !errors.Is(err, agenthook.ErrOutsideRoot) {
			return prepared, err
		}
	}
	return nativeEditPreview{}, agenthook.ErrOutsideRoot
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

func allowedReviewPath(cfg config.Config, path string) error {
	if reviewpath.Excluded(path) {
		return review.ErrForbidden
	}
	info, err := os.Lstat(path)
	if err == nil && (info.Mode()&os.ModeSymlink != 0 || reviewpath.HasMultipleLinks(info)) {
		return review.ErrForbidden
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return review.ErrForbidden
	}
	if inside, err := reviewpath.ContainsDirectory(cfg.DataDir, path); err != nil || inside {
		return review.ErrForbidden
	}
	return nil
}

func authorizeScopedPath(cfg config.Config, path string) error {
	if err := allowedReviewPath(cfg, path); err != nil {
		return err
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
