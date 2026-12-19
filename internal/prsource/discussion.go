package prsource

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type pageInfo struct {
	HasNext   bool   `json:"hasNextPage"`
	EndCursor string `json:"endCursor"`
}

type reviewComment struct {
	ID     string `json:"id"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	Review struct {
		State string `json:"state"`
	} `json:"pullRequestReview"`
}

type commentPage struct {
	Page  pageInfo        `json:"pageInfo"`
	Nodes []reviewComment `json:"nodes"`
}

type thread struct {
	ID                string      `json:"id"`
	Path              string      `json:"path"`
	Side              string      `json:"diffSide"`
	StartSide         string      `json:"startDiffSide"`
	Line              int         `json:"line"`
	StartLine         int         `json:"startLine"`
	OriginalLine      int         `json:"originalLine"`
	OriginalStartLine int         `json:"originalStartLine"`
	Outdated          bool        `json:"isOutdated"`
	Resolved          bool        `json:"isResolved"`
	Comments          commentPage `json:"comments"`
}

type discussionRevision struct {
	Base string `json:"baseRefOid"`
	Head string `json:"headRefOid"`
}

func (d discussionRevision) matches(revision Revision) bool {
	return d.Base == revision.Base && d.Head == revision.Head
}

const commentFields = "id body url author {login} pullRequestReview {state}"

const threadsQuery = "query ReviewRabbitThreads($owner:String!, $repo:String!, $number:Int!, $cursor:String) {" +
	"repository(owner:$owner,name:$repo){pullRequest(number:$number){baseRefOid headRefOid " +
	"reviewThreads(first:50,after:$cursor){pageInfo{hasNextPage endCursor} nodes {" +
	"id path diffSide startDiffSide line startLine originalLine originalStartLine isResolved isOutdated " +
	"comments(first:20){pageInfo{hasNextPage endCursor} nodes{ " + commentFields + " }}}}}}}"

const repliesQuery = "query ReviewRabbitReplies($thread:ID!, $cursor:String) {" +
	"node(id:$thread){... on PullRequestReviewThread{id isResolved pullRequest{baseRefOid headRefOid} " +
	"comments(first:50,after:$cursor){pageInfo{hasNextPage endCursor} nodes{ " + commentFields + " }}}}}"

type graphqlInput struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func (c *Client) query(ctx context.Context, token, operation, query string, variables map[string]any, output any) error {
	result := struct {
		Data   any        `json:"data"`
		Errors []struct{} `json:"errors"`
	}{Data: output}
	if _, err := c.json(ctx, token, operation, "/graphql", graphqlInput{Query: query, Variables: variables}, &result); err != nil {
		return err
	}
	if len(result.Errors) > 0 || result.Data == nil {
		return errors.New("GitHub could not return the pull request discussion")
	}
	return nil
}

type discussionLoader struct {
	client   *Client
	token    string
	revision Revision
	seen     map[string]bool
	notes    []Note
	bytes    int
}

func (l *discussionLoader) add(note Note) error {
	if l.seen[note.ID] || strings.TrimSpace(note.Body) == "" {
		return nil
	}
	link, err := url.Parse(note.URL)
	if err != nil || !validDiscussionLink(link, l.revision.Ref) {
		return errIncomplete
	}
	l.bytes += len(note.Body)
	if l.bytes > maxResponse || len(l.notes) >= maxItems {
		return errTooLarge
	}
	l.seen[note.ID] = true
	l.notes = append(l.notes, note)
	return nil
}

func validDiscussionLink(link *url.URL, ref Ref) bool {
	if link.Scheme != "https" || !strings.EqualFold(link.Host, "github.com") || link.User != nil ||
		link.RawQuery != "" || link.RawPath != "" || link.Fragment == "" {
		return false
	}
	pull := "/" + ref.Owner + "/" + ref.Repo + "/pull/" + strconv.Itoa(ref.Number)
	issue := "/" + ref.Owner + "/" + ref.Repo + "/issues/" + strconv.Itoa(ref.Number)
	path := strings.TrimSuffix(link.Path, "/")
	return strings.EqualFold(path, pull) || strings.EqualFold(path, pull+"/files") || strings.EqualFold(path, issue)
}

func (l *discussionLoader) conversation(ctx context.Context, endpoint, kind string) error {
	for page := 1; page <= maxItems/pageSize; page++ {
		var entries []struct {
			ID          int64      `json:"id"`
			Body        string     `json:"body"`
			URL         string     `json:"html_url"`
			State       string     `json:"state"`
			SubmittedAt *time.Time `json:"submitted_at"`
			User        struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		pageURL := fmt.Sprintf("%s?per_page=%d&page=%d", endpoint, pageSize, page)
		headers, err := l.client.json(ctx, l.token, kind, pageURL, nil, &entries)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if kind == "review" && (entry.State == "PENDING" || entry.SubmittedAt == nil) {
				continue
			}
			if entry.ID <= 0 {
				return errIncomplete
			}
			if err := l.add(Note{
				ID: kind + ":" + strconv.FormatInt(entry.ID, 10), Body: entry.Body, URL: entry.URL, Author: entry.User.Login,
			}); err != nil {
				return err
			}
		}
		if !hasNext(headers) {
			return nil
		}
	}
	return errTooLarge
}

func (t thread) anchor() Note {
	result := Note{Path: t.Path, Line: t.Line, Outdated: t.Outdated, ThreadID: t.ID}
	switch t.Side {
	case "LEFT":
		result.Side = "old"
	case "RIGHT":
		result.Side = "new"
	}
	start := t.StartLine
	if t.Outdated || result.Line == 0 {
		result.Line, start = t.OriginalLine, t.OriginalStartLine
		result.Outdated = true
	}
	if start > 0 {
		result.Line, result.EndLine = start, result.Line
		if t.StartSide != "" && t.StartSide != t.Side {
			result.Outdated = true
		}
	}
	return result
}

func advance(page pageInfo, cursor *string) (*string, error) {
	if !page.HasNext {
		return nil, nil
	}
	if page.EndCursor == "" || (cursor != nil && *cursor == page.EndCursor) {
		return nil, errIncomplete
	}
	return &page.EndCursor, nil
}

func (l *discussionLoader) thread(ctx context.Context, item thread) error {
	if item.Resolved {
		return nil
	}
	if item.ID == "" || !validPath(item.Path) {
		return errIncomplete
	}
	anchor := item.anchor()
	comments := item.Comments
	var cursor *string
	for range maxItems / 50 {
		for _, comment := range comments.Nodes {
			if comment.Review.State == "PENDING" {
				continue
			}
			if comment.ID == "" {
				return errIncomplete
			}
			note := anchor
			note.ID, note.Author, note.URL, note.Body = "inline:"+comment.ID, comment.Author.Login, comment.URL, comment.Body
			if err := l.add(note); err != nil {
				return err
			}
		}
		next, err := advance(comments.Page, cursor)
		if err != nil || next == nil {
			return err
		}
		cursor = next
		var response struct {
			Node struct {
				ID       string             `json:"id"`
				Resolved bool               `json:"isResolved"`
				Pull     discussionRevision `json:"pullRequest"`
				Comments commentPage        `json:"comments"`
			} `json:"node"`
		}
		if err := l.client.query(ctx, l.token, "replies", repliesQuery, map[string]any{
			"thread": item.ID, "cursor": cursor,
		}, &response); err != nil {
			return err
		}
		if response.Node.ID != item.ID || response.Node.Resolved || !response.Node.Pull.matches(l.revision) {
			return ErrChanged
		}
		comments = response.Node.Comments
	}
	return errTooLarge
}

func (l *discussionLoader) threads(ctx context.Context) error {
	var cursor *string
	for range maxItems / 50 {
		var response struct {
			Repo struct {
				Pull struct {
					discussionRevision
					Threads struct {
						Page  pageInfo `json:"pageInfo"`
						Nodes []thread `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		ref := l.revision.Ref
		if err := l.client.query(ctx, l.token, "threads", threadsQuery, map[string]any{
			"owner": ref.Owner, "repo": ref.Repo, "number": ref.Number, "cursor": cursor,
		}, &response); err != nil {
			return err
		}
		if !response.Repo.Pull.matches(l.revision) {
			return ErrChanged
		}
		for _, item := range response.Repo.Pull.Threads.Nodes {
			if err := l.thread(ctx, item); err != nil {
				return err
			}
		}
		next, err := advance(response.Repo.Pull.Threads.Page, cursor)
		if err != nil || next == nil {
			return err
		}
		cursor = next
	}
	return errTooLarge
}

// Discussion refreshes a pinned PR's submitted reviews and unresolved threads.
func (c *Client) Discussion(ctx context.Context, revision Revision, allowPrivate func(Ref) bool) ([]Note, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	token := c.credential(ctx)
	if token == "" {
		return nil, errors.New("GitHub authentication is required to read unresolved review threads")
	}
	ref := revision.Ref
	verify := func() error {
		meta, err := c.metadata(ctx, token, ref, allowPrivate)
		if err != nil {
			return err
		}
		if meta.Base.Repo.ID != revision.RepositoryID || meta.Base.SHA != revision.Base ||
			meta.Head.SHA != revision.Head || meta.Base.Repo.nonPublic() != revision.Private ||
			meta.headRepository() != revision.headRepo {
			return ErrChanged
		}
		return nil
	}
	if err := verify(); err != nil {
		return nil, err
	}
	loader := discussionLoader{client: c, token: token, revision: revision, seen: make(map[string]bool)}
	if err := loader.conversation(ctx, ref.repoPath()+"/issues/"+strconv.Itoa(ref.Number)+"/comments", "conversation"); err != nil {
		return nil, err
	}
	if err := loader.conversation(ctx, ref.pullPath()+"/reviews", "review"); err != nil {
		return nil, err
	}
	if err := loader.threads(ctx); err != nil {
		return nil, err
	}
	if err := verify(); err != nil {
		return nil, err
	}
	return loader.notes, nil
}
