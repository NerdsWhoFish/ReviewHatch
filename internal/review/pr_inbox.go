package review

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

type PRGroup struct {
	Pending      int            `json:"pending"`
	Files        []PRFileReview `json:"files"`
	DiscussionID string         `json:"discussionId,omitempty"`
}

type prInboxItem struct {
	Summary
	*PullRequest
}

func prInboxKey(threadKey, prKey string) string {
	return threadKey + "\x00" + prKey
}

func prInboxDismissed(tx *bolt.Tx, threadKey string, pr *PullRequest) bool {
	return tx.Bucket(prInboxDismissals).Get([]byte(prInboxKey(threadKey, pullRequestKey(pr.RepositoryID, pr.Number)))) != nil
}

func groupPRInboxItems(items []prInboxItem) Summary {
	priority := func(item prInboxItem) int {
		switch item.Status {
		case Pending:
			return 0
		case Stale:
			return 2
		default:
			return 1
		}
	}
	slices.SortFunc(items, func(a, b prInboxItem) int {
		if order := priority(a) - priority(b); order != 0 {
			return order
		}
		if order := b.UpdatedAt.Compare(a.UpdatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})

	first := items[0]
	summary := first.Summary
	summary.Title = fmt.Sprintf("%s/%s#%d", first.Owner, first.Repo, first.Number)
	summary.Check, summary.Reason = "", ""
	group := &PRGroup{Files: []PRFileReview{}}
	seen := make(map[string]bool)
	for _, item := range items {
		if item.SnapshotKey != first.SnapshotKey || seen[item.Path] ||
			(item.Status == Stale && first.Status != Stale) {
			continue
		}
		if item.DiscussionOnly {
			if group.DiscussionID == "" {
				group.DiscussionID = item.ID
			}
			continue
		}
		seen[item.Path] = true
		group.Files = append(group.Files, PRFileReview{
			Path: item.Path, ID: item.ID, Revision: item.Revision, Status: item.Status,
		})
		if item.Status == Pending {
			group.Pending++
		}
		if item.Status == Denied && summary.Status == Approved {
			summary.Status = Denied
		}
		if item.UpdatedAt.After(summary.UpdatedAt) {
			summary.UpdatedAt = item.UpdatedAt
		}
	}
	slices.SortFunc(group.Files, func(a, b PRFileReview) int { return strings.Compare(a.Path, b.Path) })
	for _, file := range group.Files {
		if file.Status == Pending {
			summary.ID, summary.Revision = file.ID, file.Revision
			break
		}
	}
	summary.PRGroup = group
	return summary
}

func (state prState) ownsInboxReview(item Review) bool {
	pr := item.PullRequest
	if state.Snapshot != pr.SnapshotKey || (state.SessionID != "" && state.SessionID != item.SessionID) {
		return false
	}
	if pr.DiscussionOnly {
		return state.DiscussionID == item.ID
	}
	return state.Files[pr.Path].ID == item.ID
}

func (s *Service) dismissPRRequest(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision string `json:"revision"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.dismissPR(r.Context(), r.PathValue("id"), input.Revision); err != nil {
		reply(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) dismissPR(ctx context.Context, id, revision string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.pr.dismiss")
	defer span.End()
	var key string
	var dismissed int
	var changed bool
	err := s.write(ctx, func(tx *bolt.Tx) error {
		item, err := s.visibleReview(tx, id)
		if err != nil {
			return err
		}
		pr := item.PullRequest
		if pr == nil {
			return ErrNotFound
		}
		key = pullRequestKey(pr.RepositoryID, pr.Number)
		state, err := get[prState](tx, prProgress, key)
		if errors.Is(err, errMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if revision == "" || state.Discussion != revision || !state.ownsInboxReview(item.Review) {
			return ErrConflict
		}
		owner, err := get[Session](tx, sessions, item.SessionID)
		if err != nil {
			return err
		}
		threadKey := s.sessionThreadKey(owner)
		if prInboxDismissed(tx, threadKey, pr) {
			return nil
		}
		for path, entry := range state.Files {
			if entry.Status != Pending {
				continue
			}
			file, err := get[storedReview](tx, reviews, entry.ID)
			if err != nil {
				return err
			}
			file.Status, file.Reason = Dismissed, "This pull request review was dismissed."
			if err := saveReview(tx, file); err != nil {
				return err
			}
			entry.Status = Dismissed
			state.Files[path] = entry
			dismissed++
		}
		if err := put(tx, prProgress, key, state); err != nil {
			return err
		}
		changed = true
		return put(tx, prInboxDismissals, prInboxKey(threadKey, key), true)
	})
	recordChangeOutcome(span, changed && err == nil, err)
	if err == nil && changed {
		span.SetAttributes(attribute.Int("reviewhatch.pr.files", dismissed))
		s.ops.Logger.InfoContext(ctx, "Dismissed pull request review", "pending_files", dismissed)
		s.syncPRCheckpoint(ctx, key)
		s.changed()
	}
	return err
}
