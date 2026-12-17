package review

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/prsource"
	bolt "go.etcd.io/bbolt"
)

type prDiscussion struct {
	Status string            `json:"status"`
	Notes  []prsource.Note   `json:"notes,omitempty"`
	Paths  map[string]string `json:"paths,omitempty"`
}

func recoverPRDiscussions(tx *bolt.Tx) error {
	interrupted := make(map[string]prDiscussion)
	if err := tx.Bucket(prDiscussions).ForEach(func(key, _ []byte) error {
		discussion, err := get[prDiscussion](tx, prDiscussions, string(key))
		if err == nil && discussion.Status == "loading" {
			interrupted[string(key)] = discussion
		}
		return err
	}); err != nil {
		return err
	}
	for key, discussion := range interrupted {
		discussion.Status = "unavailable"
		if discussion.Paths != nil {
			discussion.Status = "stale"
		}
		if err := put(tx, prDiscussions, key, discussion); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) startPRWork(ctx context.Context, key string, state prState, revision prsource.Revision, hasFiles bool) {
	s.reviewWorkMu.Lock()
	if s.reviewContext.Err() != nil {
		s.reviewWorkMu.Unlock()
		return
	}
	analyze := hasFiles && s.ops.AnalyzePR != nil && !s.prAnalyzing[state.Snapshot]
	if analyze {
		s.prAnalyzing[state.Snapshot] = true
	}
	s.reviewWorkers.Add(1)
	if analyze {
		s.reviewWorkers.Add(1)
	}
	s.reviewWorkMu.Unlock()

	run := func(work func(context.Context)) {
		defer s.reviewWorkers.Done()
		background, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		stop := context.AfterFunc(s.reviewContext, cancel)
		defer stop()
		work(background)
	}
	go run(func(ctx context.Context) { s.refreshPRDiscussion(ctx, key, state, revision) })
	if analyze {
		go run(func(ctx context.Context) {
			defer func() {
				s.reviewWorkMu.Lock()
				delete(s.prAnalyzing, state.Snapshot)
				s.reviewWorkMu.Unlock()
			}()
			s.ops.AnalyzePR(ctx, revision, func(path string, result AdvisoryToolsResult) {
				s.savePRTools(ctx, key, state.Snapshot, path, result)
			})
		})
	}
}

func (s *Service) refreshPRDiscussion(ctx context.Context, key string, state prState, revision prsource.Revision) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.pr.discussion")
	defer span.End()
	discussion := prDiscussion{Status: "unavailable"}
	var loadErr error
	if s.ops.LoadPRDiscussion != nil {
		discussion.Notes, loadErr = s.ops.LoadPRDiscussion(ctx, revision)
		if loadErr == nil {
			discussion.Status = "ready"
			discussion.Paths = make(map[string]string, 2*len(revision.Files))
			for _, file := range revision.Files {
				discussion.Paths[file.Path] = file.Path
			}
			for _, file := range revision.Files {
				if _, exists := discussion.Paths[file.PreviousPath]; file.PreviousPath != "" && !exists {
					discussion.Paths[file.PreviousPath] = file.Path
				}
			}
		}
	}
	if ctx.Err() != nil {
		discussion.Status = "unavailable"
	}
	// A failed or older fetch never replaces the last complete discussion.
	changed := false
	err := s.write(context.WithoutCancel(ctx), func(tx *bolt.Tx) error {
		current, err := get[prState](tx, prProgress, key)
		if err != nil || current.Discussion != state.Discussion {
			return err
		}
		if discussion.Status != "ready" {
			previous, err := get[prDiscussion](tx, prDiscussions, state.Snapshot)
			if err != nil && !errors.Is(err, errMissing) {
				return err
			}
			discussion.Notes, discussion.Paths = previous.Notes, previous.Paths
			if previous.Paths != nil {
				discussion.Status = "stale"
			}
		}
		changed = true
		return put(tx, prDiscussions, state.Snapshot, discussion)
	})
	recordChangeOutcome(span, changed, errors.Join(loadErr, err))
	if err == nil && changed {
		s.changed()
	}
}

func (s *Service) showPRDetails(tx *bolt.Tx, item *Review) error {
	pr := item.PullRequest
	key := pullRequestKey(pr.RepositoryID, pr.Number)
	state, err := get[prState](tx, prProgress, key)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	owner, err := get[Session](tx, sessions, item.SessionID)
	if err != nil {
		return err
	}
	if !prInboxDismissed(tx, s.sessionThreadKey(owner), pr) {
		pr.FeedbackAllowed = state.allowsFeedback(*item)
		if state.ownsInboxReview(*item) {
			// A fresh import rotates this token even when the head is unchanged.
			pr.DismissalRevision = state.Discussion
		}
	}
	discussion, err := get[prDiscussion](tx, prDiscussions, pr.SnapshotKey)
	if errors.Is(err, errMissing) {
		pr.DiscussionStatus = "unavailable"
		return nil
	}
	if err != nil {
		return err
	}
	pr.DiscussionStatus = discussion.Status
	seen := make(map[string]bool, len(discussion.Notes))
	for _, note := range discussion.Notes {
		path := discussion.Paths[note.Path]
		if (!pr.DiscussionOnly && path != "" && path != pr.Path) || seen[note.ID] || note.ID == "" || note.Body == "" {
			continue
		}
		seen[note.ID] = true
		annotation := Annotation{
			ID: "github:" + note.ID, Author: "github", Username: note.Author, ThreadID: note.ThreadID,
			SourceURL: githubAnnotationURL(note.URL), Comment: Comment{Body: note.Body},
		}
		if !pr.DiscussionOnly && path != "" && !note.Outdated {
			anchor := Comment{Path: pr.Path, Side: note.Side, Line: note.Line, EndLine: note.EndLine, Body: note.Body}
			if validAnchor(*item, anchor) {
				annotation.Comment = anchor
			}
		}
		if annotation.Line == 0 && note.Path != "" {
			annotation.OriginalLocation = note.Path
			if note.Line > 0 {
				annotation.OriginalLocation += fmt.Sprintf(":%d", note.Line)
			}
		}
		item.Annotations = append(item.Annotations, annotation)
	}
	return nil
}

func githubAnnotationURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil {
		return ""
	}
	return u.String()
}

func (s *Service) savePRTools(ctx context.Context, key, snapshot, path string, result AdvisoryToolsResult) {
	if ctx.Err() != nil {
		return
	}
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		state, err := get[prState](tx, prProgress, key)
		if err != nil || state.Snapshot != snapshot {
			return err
		}
		for name, entry := range state.Files {
			if path != "" && path != name {
				continue
			}
			item, err := get[storedReview](tx, reviews, entry.ID)
			if err != nil {
				return err
			}
			if item.PullRequest == nil || item.PullRequest.SnapshotKey != snapshot {
				continue
			}
			item.PullRequest.NavigationReady = result.NavigationReady
			item.PullRequest.ToolError = result.Reason
			if result.Findings != nil {
				item.Findings = result.Findings
			}
			if err := put(tx, reviews, item.ID, item); err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	if err == nil && changed {
		s.changed()
	}
}
