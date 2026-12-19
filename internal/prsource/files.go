package prsource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
)

const (
	maxFileText    = 2 << 20
	maxReviewText  = 16 << 20
	maxTreeEntries = 200000

	// Enough parallel reads to import a large PR within the load deadline while
	// staying well under GitHub's secondary rate limit for concurrent requests.
	fileConcurrency = 8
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

type treeLoad struct {
	done    chan struct{}
	entries map[string]treeEntry
	err     error
}

type fileLoader struct {
	client *Client
	token  string

	mu      sync.Mutex
	trees   map[string]*treeLoad
	entries int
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

// tree reads each directory once even when several files share it concurrently.
func (l *fileLoader) tree(ctx context.Context, repo Ref, sha string) (map[string]treeEntry, error) {
	endpoint := repo.repoPath() + "/git/trees/" + sha
	l.mu.Lock()
	load, cached := l.trees[endpoint]
	if !cached {
		if len(l.trees) >= maxItems*2 {
			l.mu.Unlock()
			return nil, errTooLarge
		}
		load = &treeLoad{done: make(chan struct{})}
		l.trees[endpoint] = load
	}
	l.mu.Unlock()
	if cached {
		select {
		case <-load.done:
			return load.entries, load.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer close(load.done)
	load.entries, load.err = l.readTree(ctx, endpoint, sha)
	return load.entries, load.err
}

func (l *fileLoader) readTree(ctx context.Context, endpoint, sha string) (map[string]treeEntry, error) {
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
	l.mu.Lock()
	l.entries += len(tree.Entries)
	tooLarge := l.entries > maxTreeEntries
	l.mu.Unlock()
	if tooLarge {
		return nil, errTooLarge
	}
	entries := make(map[string]treeEntry, len(tree.Entries))
	for _, entry := range tree.Entries {
		entries[entry.Path] = entry
	}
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

// blobLimitation decides from tree metadata alone whether a blob can be shown,
// reserving its size from the review's text budget when it can.
func blobLimitation(entry treeEntry, budget *int64) (string, error) {
	if entry.SHA == "" {
		return "", nil
	}
	if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") {
		return "This file type cannot be shown as a text diff.", nil
	}
	if entry.Size < 0 {
		return "", errIncomplete
	}
	if entry.Size > maxFileText {
		return "This file exceeds the text diff size limit.", nil
	}
	if entry.Size > *budget {
		return "This pull request exceeds the text diff size limit.", nil
	}
	*budget -= entry.Size
	return "", nil
}

func (l *fileLoader) blob(ctx context.Context, repo Ref, entry treeEntry) (*string, string, error) {
	if entry.SHA == "" {
		return nil, "", nil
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
	content := string(text)
	return &content, "", nil
}

type fileObjects struct {
	file     File
	old, new treeEntry
}

func (l *fileLoader) objects(ctx context.Context, before, after sourceTree, entry manifestFile) (fileObjects, error) {
	file := File{Path: entry.Path, PreviousPath: entry.Previous}
	oldPath := entry.Path
	switch entry.Status {
	case "renamed", "copied":
		if entry.Previous == "" || entry.Previous == entry.Path {
			return fileObjects{}, errIncomplete
		}
		oldPath = entry.Previous
	case "added", "removed", "modified", "changed", "unchanged":
	default:
		return fileObjects{}, errIncomplete
	}
	var oldObject, newObject treeEntry
	var err error
	if entry.Status != "added" {
		oldObject, err = l.entry(ctx, before, oldPath)
		if err != nil {
			return fileObjects{}, err
		}
	}
	if entry.Status != "removed" {
		newObject, err = l.entry(ctx, after, entry.Path)
		if err != nil {
			return fileObjects{}, err
		}
	}
	if (entry.Status == "removed" && entry.SHA != oldObject.SHA) ||
		(entry.Status != "removed" && entry.SHA != newObject.SHA) {
		return fileObjects{}, errIncomplete
	}
	encoded, _ := json.Marshal([]string{
		oldPath, entry.Path, entry.Status, oldObject.Mode, oldObject.SHA, newObject.Mode, newObject.SHA,
	})
	identity := sha256.Sum256(encoded)
	file.Identity = hex.EncodeToString(identity[:])
	if reviewpath.Excluded(file.Path) || reviewpath.Excluded(oldPath) {
		file.Limitation = "This path is excluded from source snapshots."
	}
	return fileObjects{file: file, old: oldObject, new: newObject}, nil
}

func (o *fileObjects) planText(budget *int64) error {
	for _, object := range []treeEntry{o.old, o.new} {
		if o.file.Limitation != "" {
			return nil
		}
		limitation, err := blobLimitation(object, budget)
		if err != nil {
			return err
		}
		o.file.Limitation = limitation
	}
	return nil
}

func (l *fileLoader) content(ctx context.Context, before, after sourceTree, objects fileObjects) (File, error) {
	file := objects.file
	if file.Limitation != "" {
		return file, nil
	}
	beforeText, limitation, err := l.blob(ctx, before.repo, objects.old)
	if err != nil || limitation != "" {
		file.Limitation = limitation
		return file, err
	}
	afterText, limitation, err := l.blob(ctx, after.repo, objects.new)
	if err != nil || limitation != "" {
		file.Limitation = limitation
		return file, err
	}
	file.Before, file.After = beforeText, afterText
	return file, nil
}

func (c *Client) loadFiles(ctx context.Context, token string, revision Revision, files []manifestFile) ([]File, error) {
	loader := &fileLoader{client: c, token: token, trees: make(map[string]*treeLoad)}
	before, err := loader.sourceTree(ctx, revision.Ref, revision.MergeBase)
	if err != nil {
		return nil, err
	}
	after, err := loader.sourceTree(ctx, revision.headRepo.ref(), revision.Head)
	if err != nil {
		return nil, err
	}
	objects := make([]fileObjects, len(files))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(fileConcurrency)
	for index, entry := range files {
		group.Go(func() (err error) {
			objects[index], err = loader.objects(groupCtx, before, after, entry)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	// Budgeting in manifest order keeps limitations independent of fetch order.
	budget := int64(maxReviewText)
	for index := range objects {
		if err := objects[index].planText(&budget); err != nil {
			return nil, err
		}
	}
	result := make([]File, len(files))
	group, groupCtx = errgroup.WithContext(ctx)
	group.SetLimit(fileConcurrency)
	for index := range objects {
		group.Go(func() (err error) {
			result[index], err = loader.content(groupCtx, before, after, objects[index])
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return result, nil
}
