package reviewtools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
)

func LintScopedProject(ctx context.Context, project Revision, profiles []LintProfile) ([]Finding, error) {
	tracer := trace.SpanFromContext(ctx).TracerProvider().Tracer(telemetryScope)
	var findings []Finding
	for _, profile := range profiles {
		if profile.Disabled {
			continue
		}
		var targets []string
		for _, file := range project.Files {
			if !matches(profile.Files, file.Path) || (fileScoped(profile) && file.After == nil) {
				continue
			}
			if project.FilesOnly {
				markers := append(slices.Clone(profile.RootMarkers), profile.ConfigFiles...)
				marked, err := scopedMarker(project, file.Path, markers)
				if err != nil {
					return nil, CheckFailure(profile.Name, err)
				}
				if profile.RequireRootMarker && !marked {
					continue
				}
				if !fileScoped(profile) || marked {
					return nil, &checkFailure{
						name: profile.Name, cause: errors.New("requires a trusted project workspace"),
						hint: "Add the workspace to trusted_projects so the check can read its project files.",
					}
				}
			}
			targets = append(targets, file.Path)
		}
		if len(targets) == 0 {
			continue
		}
		inputCtx, span := tracer.Start(ctx, "review.lint.inputs")
		inputs, err := lintSnapshotInputs(inputCtx, project, profile, targets)
		endPhase(span, err)
		if err != nil {
			return findings, CheckFailure(profile.Name, err)
		}
		scope := project
		if fileScoped(profile) {
			scope.Files = nil
			for _, file := range project.Files {
				if slices.Contains(targets, file.Path) || inputs.explicit[file.Path] {
					scope.Files = append(scope.Files, file)
				}
			}
		}
		inputs.ctx, span = tracer.Start(ctx, "review.lint.snapshot")
		snapshot, err := capture(scope, inputs)
		endPhase(span, err)
		if err != nil {
			return findings, CheckFailure(profile.Name, err)
		}
		// A cache that cannot be prepared only costs speed.
		snapshot.lintCache, _ = lintCacheFor(project, profile, time.Now())
		result, err := Lint(ctx, snapshot, []LintProfile{profile})
		// Removing a large project takes most of a second the caller need not wait for.
		go func() { _ = snapshot.Close() }()
		findings = append(findings, result...)
		if err != nil {
			return findings, err
		}
		if len(findings) > 2048 {
			return nil, CheckFailure(profile.Name, errors.New("lint findings exceed the review limit"))
		}
	}
	return findings, nil
}

func lintSnapshotInputs(ctx context.Context, project Revision, profile LintProfile, targets []string) (*snapshotInputs, error) {
	inputs := &snapshotInputs{ctx: ctx, explicit: make(map[string]bool), check: profile.Name, afterOnly: true}
	if project.FilesOnly {
		return inputs, nil
	}
	root, err := openProject(project.Root, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	changes := make(map[string]*string, len(project.Files))
	for _, file := range project.Files {
		changes[file.Path] = file.After
	}
	roots := make(map[string]bool)
	markers := append(slices.Clone(profile.RootMarkers), profile.ConfigFiles...)
	for _, target := range targets {
		selected := "."
		for dir := path.Dir(target); ; dir = path.Dir(dir) {
			for _, marker := range markers {
				name := path.Join(dir, marker)
				exists, err := selectMarker(root, name, changes, inputs.explicit)
				if err != nil {
					return nil, err
				}
				if exists && selected == "." {
					selected = dir
				}
			}
			if dir == "." {
				break
			}
		}
		roots[selected] = true
	}
	if fileScoped(profile) {
		return inputs, nil
	}
	for dir := range roots {
		inputs.directories = append(inputs.directories, dir)
		for _, extra := range profile.ContextFiles {
			if !strings.ContainsAny(extra, "*?[") {
				name := path.Join(dir, extra)
				if !sourcePath(name) {
					return nil, fmt.Errorf("configured lint input %q is excluded from snapshots", name)
				}
				inputs.explicit[name] = true
			}
		}
	}
	slices.Sort(inputs.directories)
	inputs.discover = true
	inputs.required = func(name string) bool {
		for dir := range roots {
			relative, inProject := withinLintProject(name, dir)
			if inProject && (matches(profile.Files, name) || matches(profile.ContextFiles, relative)) {
				return true
			}
		}
		return false
	}
	inputs.optional = func(name string) bool {
		for dir := range roots {
			if _, inProject := withinLintProject(name, dir); inProject {
				return true
			}
		}
		return false
	}
	return inputs, nil
}

func withinLintProject(name, dir string) (string, bool) {
	if dir == "." {
		return name, true
	}
	return strings.CutPrefix(name, dir+"/")
}

func selectMarker(root *os.Root, name string, changes map[string]*string, explicit map[string]bool) (bool, error) {
	if !sourcePath(name) {
		return false, nil
	}
	if changed, ok := changes[name]; ok {
		explicit[name] = true
		return changed != nil, nil
	}
	info, err := inputInfo(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect lint config %q: %w", name, err)
	}
	if info.IsDir() {
		return false, nil
	}
	explicit[name] = true
	return true, nil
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
