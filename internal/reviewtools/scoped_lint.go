package reviewtools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

func LintScopedProject(ctx context.Context, project Revision, profiles []LintProfile) ([]Finding, error) {
	var applicable []LintProfile
	for _, profile := range profiles {
		if profile.Disabled {
			continue
		}
		matched := false
		for _, file := range project.Files {
			if !matches(profile.Files, file.Path) || (fileScoped(profile) && file.After == nil) {
				continue
			}
			if project.FilesOnly {
				markers := append(slices.Clone(profile.RootMarkers), profile.ConfigFiles...)
				marked, err := scopedMarker(project, file.Path, markers)
				if err != nil {
					return nil, err
				}
				if profile.RequireRootMarker && !marked {
					continue
				}
				if !fileScoped(profile) || marked {
					return nil, fmt.Errorf("check %s requires a trusted project workspace", profile.Name)
				}
			}
			matched = true
		}
		if matched {
			applicable = append(applicable, profile)
		}
	}
	if len(applicable) == 0 {
		return nil, nil
	}
	snapshot, err := Capture(project)
	if err != nil {
		return nil, err
	}
	defer func() { _ = snapshot.Close() }()
	return Lint(ctx, snapshot, applicable)
}

// Unchanged project markers are absent from files-only snapshots.
func scopedMarker(project Revision, file string, markers []string) (bool, error) {
	for dir := filepath.Dir(filepath.Join(project.Root, file)); len(markers) > 0; dir = filepath.Dir(dir) {
		for _, marker := range markers {
			target := filepath.Join(dir, marker)
			index := slices.IndexFunc(project.Files, func(change File) bool {
				return filepath.Join(project.Root, change.Path) == target
			})
			if index >= 0 {
				if project.Files[index].After != nil {
					return true, nil
				}
				continue
			}
			info, err := os.Lstat(target)
			if err == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				return true, nil
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false, err
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return false, nil
}
