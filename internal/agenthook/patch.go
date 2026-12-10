package agenthook

import (
	"errors"
	"slices"
	"strings"
)

const (
	patchBegin = "*** Begin Patch"
	patchEnd   = "*** End Patch"
	patchAdd   = "*** Add File: "
	patchDel   = "*** Delete File: "
	patchEdit  = "*** Update File: "
	patchMove  = "*** Move to: "
	patchEOF   = "*** End of File"

	maxPatchLines = 128 << 10
)

func canonicalPatch(patch string) string {
	return strings.TrimRight(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
}

func (w previewWorkspace) previewPatch(patch string) ([]File, error) {
	if len(patch) > maxRevisionBytes || strings.ContainsRune(patch, 0) || strings.Count(patch, "\n") > maxPatchLines {
		return nil, errors.New("patch exceeds the preview size or encoding limit")
	}
	patch = canonicalPatch(patch)
	lines := strings.Split(patch, "\n")
	if len(lines) < 3 || lines[0] != patchBegin || lines[len(lines)-1] != patchEnd {
		return nil, errors.New("patch needs canonical begin and end markers")
	}
	lines = lines[1 : len(lines)-1]
	var files []File
	remaining := maxRevisionBytes
	for len(lines) > 0 {
		header := lines[0]
		lines = lines[1:]
		var operation, target string
		for _, candidate := range []string{patchAdd, patchDel, patchEdit} {
			if value, ok := strings.CutPrefix(header, candidate); ok {
				operation, target = candidate, value
				break
			}
		}
		if operation == "" {
			return nil, errors.New("unrecognized patch file marker")
		}
		end := len(lines)
		for i, line := range lines {
			if strings.HasPrefix(line, patchAdd) || strings.HasPrefix(line, patchDel) || strings.HasPrefix(line, patchEdit) {
				end = i
				break
			}
		}
		entries, err := w.previewPatchFile(operation, target, lines[:end], remaining)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.Before != nil {
				remaining -= len(*entry.Before)
			}
			if entry.After != nil {
				remaining -= len(*entry.After)
			}
		}
		if remaining < 0 || len(files)+len(entries) > maxFiles {
			return nil, errors.New("patch files exceed the preview size limit")
		}
		files = append(files, entries...)
		lines = lines[end:]
	}
	if err := validatePatchFiles(files); err != nil {
		return nil, err
	}
	return files, nil
}

func validatePatchFiles(files []File) error {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, strings.ToLower(file.Path))
	}
	slices.Sort(paths)
	for i, path := range paths {
		if i > 0 && paths[i-1] == path {
			return errors.New("patch targets a path more than once")
		}
		index, _ := slices.BinarySearch(paths, path+"/")
		if index < len(paths) && strings.HasPrefix(paths[index], path+"/") {
			return errors.New("patch treats a file as a directory")
		}
	}
	return nil
}

func (w previewWorkspace) patchPath(target string) (string, error) {
	if target != strings.TrimSpace(target) || strings.Contains(target, "://") {
		return "", errors.New("patch needs a canonical local path")
	}
	return w.path(target)
}

func (w previewWorkspace) previewPatchFile(operation, target string, lines []string, limit int) ([]File, error) {
	path, err := w.patchPath(target)
	if err != nil {
		return nil, err
	}
	before, err := w.read(path, limit)
	if err != nil {
		return nil, err
	}
	if operation == patchAdd {
		if before != nil {
			return nil, errors.New("patch add target already exists")
		}
		var content strings.Builder
		for _, line := range lines {
			text, ok := strings.CutPrefix(line, "+")
			if !ok {
				return nil, errors.New("patch add body requires plus-prefixed lines")
			}
			content.WriteString(text)
			content.WriteByte('\n')
		}
		after := content.String()
		return []File{{Path: path, After: &after}}, nil
	}
	if before == nil {
		return nil, errors.New("patch update or deletion requires an existing text file")
	}
	if operation == patchDel {
		if len(lines) != 0 {
			return nil, errors.New("patch delete marker cannot contain a body")
		}
		return []File{{Path: path, Before: before}}, nil
	}
	var destination string
	if len(lines) > 0 {
		if raw, ok := strings.CutPrefix(lines[0], patchMove); ok {
			destination, err = w.patchPath(raw)
			if err != nil {
				return nil, err
			}
			existing, err := w.read(destination, limit-len(*before))
			if err != nil || existing != nil {
				return nil, errors.New("patch move requires a safe, absent destination")
			}
			lines = lines[1:]
		}
	}
	if len(lines) == 0 {
		return nil, errors.New("patch update contains no changes")
	}
	after, err := patchUpdate(*before, lines, limit-len(*before))
	if err != nil {
		return nil, err
	}
	if destination != "" {
		return []File{{Path: path, Before: before}, {Path: destination, After: &after}}, nil
	}
	return []File{{Path: path, Before: before, After: &after}}, nil
}

type patchContext struct {
	old int
	new int
}

type patchHunk struct {
	anchor  string
	old     []string
	new     []string
	context []patchContext
	atEOF   bool
}

func parsePatchHunk(lines []string) (patchHunk, []string, error) {
	var hunk patchHunk
	if lines[0] == "@@" {
		lines = lines[1:]
	} else if anchor, ok := strings.CutPrefix(lines[0], "@@ "); ok {
		if anchor == "" || anchor != strings.TrimSpace(anchor) {
			return hunk, nil, errors.New("invalid patch anchor")
		}
		hunk.anchor = anchor
		lines = lines[1:]
	}
	for len(lines) > 0 {
		line := lines[0]
		if strings.HasPrefix(line, "@@") {
			break
		}
		lines = lines[1:]
		if line == patchEOF {
			hunk.atEOF = true
			break
		}
		if line == "" || strings.HasPrefix(strings.TrimSpace(line), "*** ") || strings.HasPrefix(strings.TrimSpace(line), "@@") {
			return hunk, nil, errors.New("invalid or noncanonical patch hunk line")
		}
		switch line[0] {
		case ' ':
			hunk.context = append(hunk.context, patchContext{len(hunk.old), len(hunk.new)})
			hunk.old = append(hunk.old, line[1:])
			hunk.new = append(hunk.new, line[1:])
		case '-':
			hunk.old = append(hunk.old, line[1:])
		case '+':
			hunk.new = append(hunk.new, line[1:])
		default:
			return hunk, nil, errors.New("invalid patch hunk prefix")
		}
	}
	if len(hunk.old)+len(hunk.new) == 0 {
		return hunk, nil, errors.New("empty patch hunk")
	}
	return hunk, lines, nil
}
