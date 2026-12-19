package review

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type ThemeSettings struct {
	Base   string            `json:"base"`
	Colors map[string]string `json:"colors,omitempty"`
}

func (s *Service) closeSessionRequest(w http.ResponseWriter, r *http.Request) {
	var input struct{}
	if decode(w, r, &input) {
		reply(w, nil, s.CloseSession(r.Context(), r.PathValue("id")))
	}
}

func (s *Service) StartSession(ctx context.Context, sessionID string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.start")
	defer span.End()
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil || (session.Started && !session.Hidden) {
			return err
		}
		session.Started, session.Hidden = true, false
		changed = true
		return put(tx, sessions, sessionID, session)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func (s *Service) CloseSession(ctx context.Context, sessionID string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.close")
	defer span.End()
	changed := false
	var reviewerThread string
	err := s.write(ctx, func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil {
			return err
		}
		group, err := s.threadSessions(tx, session)
		if err != nil {
			return err
		}
		for _, peer := range group {
			if peer.Hidden {
				continue
			}
			peer.Hidden = true
			if err := put(tx, sessions, peer.ID, peer); err != nil {
				return err
			}
			changed = true
		}
		if s.reviewerWork != nil {
			reviewerThread, err = closeReviewerRuntime(tx, s.sessionThreadKey(session))
			if err != nil {
				return err
			}
			return eachOpenReviewerBatch(tx, func(item storedReview) error {
				if reviewerThread == "" || item.ReviewerBatch.RuntimeID != reviewerThread {
					return nil
				}
				skipReviewers(&item, "The originating chat closed.")
				changed = true
				return finishReviewerBatch(tx, &item)
			})
		}
		return nil
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	if err == nil && reviewerThread != "" {
		s.reviewerWork.cancelThread(reviewerThread)
		if s.ops.CloseReviewer != nil {
			s.ops.CloseReviewer(reviewerThread, "")
		}
		s.wakeReviewerWork()
	}
	return err
}

func (s *Service) Inbox() (Inbox, error) {
	view := Inbox{
		Sessions: []Session{}, Reviews: []Summary{}, RecentActivityLimit: s.recentLimit,
		ReviewSound: s.ops.ReviewSound == nil || *s.ops.ReviewSound, Theme: s.ops.Theme,
		WrapLines: s.ops.WrapLines == nil || *s.ops.WrapLines,
	}
	hidden := map[string]bool{}
	var withActivity map[string]bool
	var membership map[string]inboxMembership
	tasks := s.tasks.forInbox()
	queued := s.queuedNativeSummaries()
	pullRequests := make(map[string][]prInboxItem)
	project := func(item Summary) Summary {
		if member, ok := membership[item.SessionID]; ok {
			item.SessionID = member.primary
			item.WorkingDirectory = member.directory
		}
		return item
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		var records []Session
		if err := each(tx, sessions, func(session Session) error {
			records = append(records, session)
			return nil
		}); err != nil {
			return err
		}
		view.Sessions, membership, withActivity = s.inboxThreads(records, tasks)
		groups := make(map[string][]Session)
		for _, record := range records {
			thread := membership[record.ID].thread
			groups[thread] = append(groups[thread], record)
		}
		for i, session := range view.Sessions {
			hidden[session.ID] = session.Hidden
			thread := membership[session.ID].thread
			options, err := s.reviewerOptions(tx, thread, groups[thread])
			if err != nil {
				return err
			}
			view.Sessions[i].AgentReviewers = options
			queue, err := get[storedEditQueue](tx, editQueues, thread)
			if err != nil && !errors.Is(err, errMissing) {
				return err
			}
			if queue.ID != "" && queue.visible(time.Now()) {
				summary := queue.EditQueue
				summary.Paths = nil
				view.Sessions[i].EditQueue = &summary
				withActivity[session.ID] = true
			}
		}
		view.SessionAliases = make(map[string]string)
		for id, member := range membership {
			if member.primary != id {
				view.SessionAliases[id] = member.primary
			}
		}
		for _, item := range queued {
			if tx.Bucket(reviewSummaries).Get([]byte(item.ID)) == nil && membership[item.SessionID].primary != "" {
				summary := project(item)
				withActivity[summary.SessionID] = true
				view.Reviews = append(view.Reviews, summary)
			}
		}
		return each(tx, reviewSummaries, func(item reviewIndex) error {
			pr := item.PullRequest
			if (item.Status == Linting && item.CheckStage == "") || !s.prReviewAllowed(Review{PullRequest: pr}) {
				return nil
			}
			thread := membership[item.SessionID].thread
			if pr != nil && (prInboxDismissed(tx, thread, pr) || item.Status == Dismissed) {
				return nil
			}
			summary := project(item.Summary)
			withActivity[summary.SessionID] = true
			if pr != nil {
				if !hidden[summary.SessionID] || activeInInbox(summary.Status) {
					key := prInboxKey(thread, pullRequestKey(pr.RepositoryID, pr.Number))
					pullRequests[key] = append(pullRequests[key], prInboxItem{summary, pr})
				}
				return nil
			}
			if summary.CheckStage != "" || activeInInbox(summary.Status) || slices.ContainsFunc(summary.AgentReviews, ReviewerResult.pending) ||
				(!hidden[summary.SessionID] && s.recentLimit > 0) {
				view.Reviews = append(view.Reviews, summary)
			}
			return nil
		})
	})
	for _, items := range pullRequests {
		view.Reviews = append(view.Reviews, groupPRInboxItems(items))
	}
	for _, question := range s.questionSummaries() {
		question = project(question)
		if activeInInbox(question.Status) || (!hidden[question.SessionID] && s.recentLimit > 0) {
			view.Reviews = append(view.Reviews, question)
		}
	}
	view.Sessions = slices.DeleteFunc(view.Sessions, func(session Session) bool {
		return !withActivity[session.ID]
	})
	slices.SortFunc(view.Reviews, func(a, b Summary) int {
		if order := b.UpdatedAt.Compare(a.UpdatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	recent := make(map[string]int, len(view.Sessions))
	view.Reviews = slices.DeleteFunc(view.Reviews, func(item Summary) bool {
		if item.CheckStage != "" || activeInInbox(item.Status) || slices.ContainsFunc(item.AgentReviews, ReviewerResult.pending) {
			return false
		}
		recent[item.SessionID]++
		return recent[item.SessionID] > s.recentLimit
	})
	return view, err
}

func activeInInbox(status string) bool {
	return status == Pending || status == Released
}

func inboxSummary(item Review) Summary {
	summary := item.Summary
	summary.Reason = ""
	switch {
	case item.PullRequest != nil && item.PullRequest.ToolError != "":
		summary.Check = "failed"
		summary.Reason = item.PullRequest.ToolError
	case item.Status == CheckFailed:
		summary.Check = "failed"
		summary.Reason = item.Reason
	case item.Status == Denied && slices.ContainsFunc(item.Findings, func(f Finding) bool { return f.Blocking }):
		summary.Check = "rejected"
	}
	return summary
}
