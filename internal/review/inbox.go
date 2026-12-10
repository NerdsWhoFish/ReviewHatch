package review

import (
	"context"
	"net/http"
	"slices"
	"strings"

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

func (s *Service) CloseSession(ctx context.Context, sessionID string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.close")
	defer span.End()
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil || session.Hidden {
			return err
		}
		session.Hidden = true
		changed = true
		return put(tx, sessions, sessionID, session)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func (s *Service) Inbox() (Inbox, error) {
	view := Inbox{
		Sessions: []Session{}, Reviews: []Summary{}, RecentActivityLimit: s.recentLimit,
		ReviewSound: s.ops.ReviewSound == nil || *s.ops.ReviewSound, Theme: s.ops.Theme,
	}
	hidden := map[string]bool{}
	withActivity := map[string]bool{}
	tasks := s.tasks.forInbox()
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := each(tx, sessions, func(session Session) error {
			public := session.public()
			if snapshot := tasks[session.ID]; len(snapshot) > 0 {
				if !session.Hidden {
					public.Tasks = snapshot
				}
				withActivity[session.ID] = true
			}
			view.Sessions = append(view.Sessions, public)
			hidden[session.ID] = session.Hidden
			if session.QuestionActivity {
				withActivity[session.ID] = true
			}
			return nil
		}); err != nil {
			return err
		}
		return each(tx, reviews, func(item storedReview) error {
			if item.Status == Linting {
				return nil
			}
			withActivity[item.SessionID] = true
			if activeInInbox(item.Status) || (!hidden[item.SessionID] && s.recentLimit > 0) {
				view.Reviews = append(view.Reviews, inboxSummary(item.Review))
			}
			return nil
		})
	})
	for _, question := range s.questionSummaries() {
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
		if activeInInbox(item.Status) {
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
	switch {
	case item.Status == CheckFailed:
		summary.Check = "failed"
	case item.Status == Denied && slices.ContainsFunc(item.Findings, func(f Finding) bool { return f.Blocking }):
		summary.Check = "rejected"
	}
	return summary
}
