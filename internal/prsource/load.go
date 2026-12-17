package prsource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type repository struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Private    bool   `json:"private"`
	Visibility string `json:"visibility"`
	Owner      struct {
		Login string `json:"login"`
	} `json:"owner"`
}

func (r repository) ref() Ref { return Ref{Owner: r.Owner.Login, Repo: r.Name} }

func (r repository) nonPublic() bool {
	return r.Private || r.Visibility == "internal" || r.Visibility == "private"
}

type pullEndpoint struct {
	SHA  string     `json:"sha"`
	Repo repository `json:"repo"`
}

type pullMetadata struct {
	Number       int          `json:"number"`
	Title        string       `json:"title"`
	ChangedFiles int          `json:"changed_files"`
	Base         pullEndpoint `json:"base"`
	Head         pullEndpoint `json:"head"`
}

func (m pullMetadata) headRepository() repository {
	if m.Head.Repo.ID == 0 {
		return m.Base.Repo
	}
	return m.Head.Repo
}

func (c *Client) metadata(ctx context.Context, token string, ref Ref, allowPrivate func(Ref) bool) (pullMetadata, error) {
	var meta pullMetadata
	if _, err := c.json(ctx, token, "pull", ref.pullPath(), nil, &meta); err != nil {
		return meta, err
	}
	if meta.Number != ref.Number || meta.Base.Repo.ID <= 0 || !shaPattern.MatchString(meta.Base.SHA) ||
		!shaPattern.MatchString(meta.Head.SHA) || !strings.EqualFold(meta.Base.Repo.Owner.Login, ref.Owner) ||
		!strings.EqualFold(meta.Base.Repo.Name, ref.Repo) {
		return meta, errIncomplete
	}
	if meta.ChangedFiles < 0 || meta.ChangedFiles > maxItems ||
		(meta.Head.Repo.ID != 0 && !validRepository(meta.Head.Repo.Owner.Login, meta.Head.Repo.Name)) {
		return meta, errIncomplete
	}
	if meta.Base.Repo.nonPublic() && (allowPrivate == nil || !allowPrivate(ref)) {
		return meta, ErrPrivate
	}
	head := meta.headRepository()
	if head.ID == meta.Base.Repo.ID {
		if !strings.EqualFold(head.Owner.Login, ref.Owner) || !strings.EqualFold(head.Name, ref.Repo) ||
			head.nonPublic() != meta.Base.Repo.nonPublic() {
			return meta, errIncomplete
		}
	} else if head.nonPublic() && (allowPrivate == nil || !allowPrivate(head.ref())) {
		return meta, ErrPrivate
	}
	return meta, nil
}

func (c *Client) mergeBase(ctx context.Context, token string, ref Ref, meta pullMetadata) (string, error) {
	var comparison struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	endpoint := ref.repoPath() + "/compare/" + meta.Base.SHA + "..." + meta.Head.SHA + "?per_page=1"
	_, err := c.json(ctx, token, "merge_base", endpoint, nil, &comparison)
	if errors.Is(err, ErrUnauthorized) && meta.Head.Repo.ID != 0 && meta.Head.Repo.ID != meta.Base.Repo.ID {
		endpoint = ref.repoPath() + "/compare/" + meta.Base.SHA + "..." + meta.Head.Repo.Owner.Login + ":" + meta.Head.SHA + "?per_page=1"
		_, err = c.json(ctx, token, "merge_base", endpoint, nil, &comparison)
	}
	if err != nil {
		return "", err
	}
	if !shaPattern.MatchString(comparison.MergeBase.SHA) {
		return "", errIncomplete
	}
	return comparison.MergeBase.SHA, nil
}

type manifestFile struct {
	Path     string `json:"filename"`
	Previous string `json:"previous_filename"`
	Status   string `json:"status"`
	SHA      string `json:"sha"`
}

func (c *Client) manifest(ctx context.Context, token string, ref Ref, count int) ([]manifestFile, error) {
	files := make([]manifestFile, 0, count)
	seen := make(map[string]bool, count)
	for page := 1; page <= maxItems/pageSize; page++ {
		var batch []manifestFile
		endpoint := fmt.Sprintf("%s/files?per_page=%d&page=%d", ref.pullPath(), pageSize, page)
		headers, err := c.json(ctx, token, "manifest", endpoint, nil, &batch)
		if err != nil {
			return nil, err
		}
		for _, entry := range batch {
			if !validPath(entry.Path) || seen[entry.Path] || len(files) == count ||
				(entry.Previous != "" && !validPath(entry.Previous)) {
				return nil, errIncomplete
			}
			seen[entry.Path] = true
			files = append(files, entry)
		}
		if !hasNext(headers) && len(files) == count {
			return files, nil
		}
		if !hasNext(headers) || len(batch) == 0 {
			return nil, errIncomplete
		}
	}
	return nil, errIncomplete
}

func (c *Client) Load(ctx context.Context, rawURL string, allowPrivate func(Ref) bool) (Revision, error) {
	ref, err := Parse(rawURL)
	if err != nil {
		return Revision{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	revision, err := c.load(ctx, ref, allowPrivate)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Revision{}, ErrTimedOut
	}
	return revision, err
}

func (c *Client) load(ctx context.Context, ref Ref, allowPrivate func(Ref) bool) (Revision, error) {
	token := c.credential(ctx)
	meta, err := c.metadata(ctx, token, ref, allowPrivate)
	if err != nil {
		return Revision{}, err
	}
	mergeBase, err := c.mergeBase(ctx, token, ref, meta)
	if err != nil {
		return Revision{}, err
	}
	manifest, err := c.manifest(ctx, token, ref, meta.ChangedFiles)
	if err != nil {
		return Revision{}, err
	}
	result := Revision{
		Ref: ref, RepositoryID: meta.Base.Repo.ID, URL: ref.link(), Title: meta.Title,
		Base: meta.Base.SHA, MergeBase: mergeBase, Head: meta.Head.SHA, headRepo: meta.headRepository(),
		Private: meta.Base.Repo.nonPublic(),
	}
	if len(manifest) != 0 {
		result.Files, err = c.loadFiles(ctx, token, result, manifest)
		if err != nil {
			return Revision{}, err
		}
	}
	current, err := c.metadata(ctx, token, ref, allowPrivate)
	if err != nil {
		return Revision{}, err
	}
	if current.Base != meta.Base || current.Head != meta.Head || current.ChangedFiles != meta.ChangedFiles {
		return Revision{}, ErrChanged
	}
	return result, nil
}
