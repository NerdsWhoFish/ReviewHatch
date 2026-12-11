package prsource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/NerdsWhoFish/ReviewHatch/internal/reviewpath"
)

const (
	maxFileText    = 2 << 20
	maxReviewText  = 16 << 20
	maxTreeEntries = 200000
)

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

type sourceTree struct {
	repo Ref
	root string
}

type fileLoader struct {
	client    *Client
	token     string
	trees     map[string]map[string]treeEntry
	entries   int
	textBytes int
}

func (l *fileLoader) sourceTree(ctx context.Context, repo Ref, sha string) (sourceTree, error) {
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, err := l.client.json(ctx, l.token, "commit", repo.repoPath()+"/git/commits/"+sha, nil, &commit); err != nil {
		return sourceTree{}, err
	}
	if commit.SHA != sha || !shaPattern.MatchString(commit.Tree.SHA) {
		return sourceTree{}, errIncomplete
	}
	return sourceTree{repo: repo, root: commit.Tree.SHA}, nil
}

func (l *fileLoader) tree(ctx context.Context, repo Ref, sha string) (map[string]treeEntry, error) {
	endpoint := repo.repoPath() + "/git/trees/" + sha
	if cached, ok := l.trees[endpoint]; ok {
		return cached, nil
	}
	var tree struct {
		SHA       string      `json:"sha"`
		Entries   []treeEntry `json:"tree"`
		Truncated bool        `json:"truncated"`
	}
	if _, err := l.client.json(ctx, l.token, "tree", endpoint, nil, &tree); err != nil {
		return nil, err
	}
	if tree.SHA != sha || tree.Truncated {
		return nil, errIncomplete
	}
	l.entries += len(tree.Entries)
	if l.entries > maxTreeEntries || len(l.trees) >= maxItems*2 {
		return nil, errTooLarge
	}
	entries := make(map[string]treeEntry, len(tree.Entries))
	for _, entry := range tree.Entries {
		entries[entry.Path] = entry
	}
	l.trees[endpoint] = entries
	return entries, nil
}

func (l *fileLoader) entry(ctx context.Context, source sourceTree, path string) (treeEntry, error) {
	sha := source.root
	parts := strings.Split(path, "/")
	for index, part := range parts {
		tree, err := l.tree(ctx, source.repo, sha)
		if err != nil {
			return treeEntry{}, err
		}
		entry, found := tree[part]
		if !found || !shaPattern.MatchString(entry.SHA) {
			return treeEntry{}, errIncomplete
		}
		if index == len(parts)-1 {
			return entry, nil
		}
		if entry.Type != "tree" {
			return treeEntry{}, errIncomplete
		}
		sha = entry.SHA
	}
	return treeEntry{}, errIncomplete
}

func (l *fileLoader) blob(ctx context.Context, repo Ref, entry treeEntry) (*string, string, error) {
	if entry.SHA == "" {
		return nil, "", nil
	}
	if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") {
		return nil, "This file type cannot be shown as a text diff.", nil
	}
	if entry.Size < 0 {
		return nil, "", errIncomplete
	}
	if entry.Size > maxFileText {
		return nil, "This file exceeds the text diff size limit.", nil
	}
	if int64(l.textBytes)+entry.Size > maxReviewText {
		return nil, "This pull request exceeds the text diff size limit.", nil
	}
	var blob struct {
		SHA      string `json:"sha"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if _, err := l.client.json(ctx, l.token, "blob", repo.repoPath()+"/git/blobs/"+entry.SHA, nil, &blob); err != nil {
		return nil, "", err
	}
	text, err := base64.StdEncoding.DecodeString(blob.Content)
	if err != nil || blob.SHA != entry.SHA || blob.Encoding != "base64" || int64(len(text)) != entry.Size {
		return nil, "", errIncomplete
	}
	if bytes.IndexByte(text, 0) >= 0 || !utf8.Valid(text) {
		return nil, "This file has binary or unsupported text content.", nil
	}
	l.textBytes += len(text)
	content := string(text)
	return &content, "", nil
}

func (l *fileLoader) file(ctx context.Context, before, after sourceTree, entry manifestFile) (File, error) {
	file := File{Path: entry.Path, PreviousPath: entry.Previous}
	oldPath := entry.Path
	switch entry.Status {
	case "renamed", "copied":
		if entry.Previous == "" || entry.Previous == entry.Path {
			return File{}, errIncomplete
		}
		oldPath = entry.Previous
	case "added", "removed", "modified", "changed", "unchanged":
	default:
		return File{}, errIncomplete
	}
	var oldObject, newObject treeEntry
	var err error
	if entry.Status != "added" {
		oldObject, err = l.entry(ctx, before, oldPath)
		if err != nil {
			return File{}, err
		}
	}
	if entry.Status != "removed" {
		newObject, err = l.entry(ctx, after, entry.Path)
		if err != nil {
			return File{}, err
		}
	}
	if (entry.Status == "removed" && entry.SHA != oldObject.SHA) ||
		(entry.Status != "removed" && entry.SHA != newObject.SHA) {
		return File{}, errIncomplete
	}
	encoded, _ := json.Marshal([]string{
		oldPath, entry.Path, entry.Status, oldObject.Mode, oldObject.SHA, newObject.Mode, newObject.SHA,
	})
	identity := sha256.Sum256(encoded)
	file.Identity = hex.EncodeToString(identity[:])
	if reviewpath.Excluded(file.Path) || reviewpath.Excluded(oldPath) {
		file.Limitation = "This path is excluded from source snapshots."
		return file, nil
	}
	beforeText, limitation, err := l.blob(ctx, before.repo, oldObject)
	if err != nil || limitation != "" {
		file.Limitation = limitation
		return file, err
	}
	afterText, limitation, err := l.blob(ctx, after.repo, newObject)
	if err != nil || limitation != "" {
		file.Limitation = limitation
		return file, err
	}
	file.Before, file.After = beforeText, afterText
	return file, nil
}

func (c *Client) loadFiles(ctx context.Context, token string, revision Revision, files []manifestFile) ([]File, error) {
	loader := fileLoader{client: c, token: token, trees: make(map[string]map[string]treeEntry)}
	before, err := loader.sourceTree(ctx, revision.Ref, revision.MergeBase)
	if err != nil {
		return nil, err
	}
	after, err := loader.sourceTree(ctx, revision.headRepo.ref(), revision.Head)
	if err != nil {
		return nil, err
	}
	result := make([]File, 0, len(files))
	for _, entry := range files {
		file, err := loader.file(ctx, before, after, entry)
		if err != nil {
			return nil, err
		}
		result = append(result, file)
	}
	return result, nil
}
