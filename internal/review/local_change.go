package review

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const (
	LocalChangeKind          = "local-change"
	LocalChangeQuestionEvent = "local_change_question"
	LocalChangeDecisionEvent = "local_change_decision"
)

var ErrLocalChangeMoved = errors.New("the local change no longer matches this review. Submit a new full-change review")

type LocalChangeInputError string

func (e LocalChangeInputError) Error() string { return string(e) }

type LocalChange struct {
	Base            string            `json:"base"`
	MergeBase       string            `json:"mergeBase"`
	Notes           map[string]string `json:"notes,omitempty"`
	Digest          string            `json:"digest"`
	NavigationReady bool              `json:"navigationReady,omitempty"`
	ToolsChecked    bool              `json:"toolsChecked,omitempty"`
	ToolError       string            `json:"toolError,omitempty"`
}

type LocalChangeSet struct {
	Base      string
	MergeBase string
	Files     []File
	Notes     map[string]string
	Committed bool
}

type LocalChangeRequest struct {
	Base  string `json:"base,omitempty"`
	Title string `json:"title,omitempty"`
}

type LocalChangeStatus struct {
	ID             string `json:"id"`
	SessionID      string `json:"sessionId"`
	Revision       string `json:"revision"`
	Status         string `json:"status"`
	Current        bool   `json:"current"`
	ReadyToPublish bool   `json:"readyToPublish"`
}

func (s *Service) SubmitLocalChange(ctx context.Context, session Session, input LocalChangeRequest) (LocalChangeStatus, error) {
	if s.ops.LoadLocalChange == nil || len(input.Base) > 255 {
		return LocalChangeStatus{}, ErrInvalid
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "Review local change"
	}
	if !validLabel(title, 240) {
		return LocalChangeStatus{}, ErrInvalid
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.local_change.collect")
	defer span.End()
	change, err := s.ops.LoadLocalChange(ctx, session, input.Base)
	if err != nil {
		recordChangeOutcome(span, false, err)
		return LocalChangeStatus{}, err
	}
	info := &LocalChange{Base: change.Base, MergeBase: change.MergeBase, Notes: change.Notes, Digest: localChangeDigest(change)}
	proposal := Proposal{RequestID: rand.Text(), Kind: "edit", Title: title, Files: change.Files, PayloadDigest: info.Digest}
	if !validProposal(proposal) || !s.pathsAllowed(session, "", change.Files) {
		return LocalChangeStatus{}, ErrInvalid
	}
	proposal.Kind, proposal.LocalChange = LocalChangeKind, info
	item, _, err := s.begin(ctx, session, proposal)
	recordChangeOutcome(span, err == nil, err)
	if err != nil {
		return LocalChangeStatus{}, err
	}
	span.SetAttributes(attribute.Int("reviewhatch.local_change.files", len(change.Files)))
	s.startLocalChangeWork(ctx, session, item.Review)
	s.wakeReviewerWork()
	s.notifyInbox(ctx)
	return localStatus(item.Review, true, change.Committed), nil
}

func (s *Service) startLocalChangeWork(ctx context.Context, session Session, item Review) {
	if s.ops.AnalyzeLocalChange == nil || item.LocalChange == nil || item.LocalChange.ToolsChecked {
		return
	}
	s.reviewWorkMu.Lock()
	if s.reviewContext.Err() != nil || s.changeAnalyzing[item.ID] {
		s.reviewWorkMu.Unlock()
		return
	}
	s.changeAnalyzing[item.ID] = true
	s.reviewWorkers.Add(1)
	s.reviewWorkMu.Unlock()
	go func() {
		defer s.reviewWorkers.Done()
		defer func() {
			s.reviewWorkMu.Lock()
			delete(s.changeAnalyzing, item.ID)
			s.reviewWorkMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		stop := context.AfterFunc(s.reviewContext, cancel)
		defer stop()
		ctx, span := s.ops.Tracer.Start(ctx, "review.local_change.analyze")
		defer span.End()
		current, err := s.Review(item.ID)
		if err != nil || current.LocalChange.ToolsChecked {
			return
		}
		update := func(result AdvisoryToolsResult, complete bool) {
			span.SetAttributes(
				attribute.Bool("reviewhatch.navigation.ready", result.NavigationReady),
				attribute.Int("reviewhatch.lint.findings", len(result.Findings)),
			)
			if result.Reason != "" {
				span.SetStatus(codes.Error, "advisory tools incomplete")
			}
			err := s.write(s.reviewContext, func(tx *bolt.Tx) error {
				current, err := get[storedReview](tx, reviews, item.ID)
				if err != nil {
					return err
				}
				current.LocalChange.NavigationReady = result.NavigationReady
				current.LocalChange.ToolError = result.Reason
				current.LocalChange.ToolsChecked = complete
				if result.Findings != nil {
					current.Findings = result.Findings
				}
				if complete {
					markAgentReviewReady(&current)
				}
				return storeReview(tx, current)
			})
			if err == nil {
				s.changed()
				s.wakeReviewerWork()
			}
		}
		var final AdvisoryToolsResult
		s.ops.AnalyzeLocalChange(ctx, session, item, func(result AdvisoryToolsResult) {
			if result.NavigationReady && !final.NavigationReady {
				update(result, false)
			}
			final = result
		})
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			final.Reason = "Advisory lint and code navigation reached their time limit."
		}
		update(final, true)
	}()
}

func (s *Service) LocalChangeStatus(ctx context.Context, session Session, id string) (LocalChangeStatus, error) {
	item, err := s.Review(id)
	if err != nil {
		return LocalChangeStatus{}, err
	}
	if item.SessionID != session.ID || item.Kind != LocalChangeKind {
		return LocalChangeStatus{}, ErrForbidden
	}
	committed, err := s.verifyLocalChange(ctx, item)
	return localStatus(item, err == nil, committed), nil
}

func localStatus(item Review, current, committed bool) LocalChangeStatus {
	return LocalChangeStatus{
		ID: item.ID, SessionID: item.SessionID, Revision: item.Revision, Status: item.Status, Current: current,
		ReadyToPublish: item.Status == Approved && current && committed,
	}
}

func (s *Service) verifyLocalChange(ctx context.Context, item Review) (bool, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.local_change.verify")
	defer span.End()
	if item.LocalChange == nil || s.ops.LoadLocalChange == nil {
		return false, ErrConflict
	}
	session, err := s.reviewOwner(item.SessionID)
	if err != nil {
		return false, err
	}
	change, err := s.ops.LoadLocalChange(ctx, session, item.LocalChange.Base)
	if err != nil || localChangeDigest(change) != item.LocalChange.Digest {
		span.SetAttributes(attribute.Bool("reviewhatch.local_change.current", false))
		return false, ErrLocalChangeMoved
	}
	span.SetAttributes(
		attribute.Bool("reviewhatch.local_change.current", true),
		attribute.Bool("reviewhatch.local_change.committed", change.Committed),
	)
	return change.Committed, nil
}

func localChangeDigest(change LocalChangeSet) string {
	change.Committed = false
	encoded, _ := json.Marshal(change)
	return tokenDigest(string(encoded))
}
