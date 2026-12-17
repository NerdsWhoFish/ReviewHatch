package review

import (
	"context"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

type ClaudeQuestionCall struct {
	ToolUseID string           `json:"toolUseId"`
	Prompts   []QuestionPrompt `json:"prompts"`
}

func (s *Service) claudeQuestionRequest(w http.ResponseWriter, r *http.Request, session Session) {
	var input ClaudeQuestionCall
	if decode(w, r, &input) {
		answers, err := s.holdClaudeQuestion(r.Context(), session, input)
		reply(w, answers, err)
	}
}

func (s *Service) holdClaudeQuestion(ctx context.Context, session Session, call ClaudeQuestionCall) (map[string]string, error) {
	if session.Agent != "claude" || !s.sessionAuthorized(session) {
		return nil, ErrForbidden
	}
	if !validLabel(call.ToolUseID, 180) || !validQuestionPrompts(call.Prompts) {
		return nil, ErrInvalid
	}
	q := s.questions
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	stop := context.AfterFunc(q.ctx, cancel)
	defer stop()
	ctx, span := s.ops.Tracer.Start(ctx, "review.question.claude")
	defer span.End()

	key := questionWatch{SessionID: session.ID, NativeQuestionCall: NativeQuestionCall{ToolUseID: call.ToolUseID}}
	q.mu.Lock()
	if q.ctx.Err() != nil || q.watches[key] || len(q.watches) >= maxQuestionObservers {
		q.mu.Unlock()
		recordChangeOutcome(span, false, ErrConflict)
		return nil, ErrConflict
	}
	q.watches[key] = true
	q.workers.Add(1)
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		delete(q.watches, key)
		q.mu.Unlock()
		q.workers.Done()
	}()
	if err := s.reopenQuestionSession(ctx, session); err != nil {
		recordChangeOutcome(span, false, err)
		return nil, err
	}
	q.mu.Lock()
	record := q.addRecord(session, key, cancel, "Claude Code question", call.Prompts)
	q.mu.Unlock()
	if record == nil {
		recordChangeOutcome(span, false, ErrConflict)
		return nil, ErrConflict
	}
	s.changed()
	s.notifyInbox(ctx)

	var answers map[string]string
	select {
	case answers = <-record.answers:
	case <-ctx.Done():
	}
	q.mu.Lock()
	finished := record.review.Status == Pending
	if finished {
		status, reason := Cancelled, "Answer this question in Claude Code."
		if answers != nil && ctx.Err() == nil {
			status, reason = Resolved, "The answer was sent to the Claude Code hook."
			s.recordQuestionReplies(record, answers)
		}
		s.finishQuestionLocked(record, status, reason)
	}
	status := record.review.Status
	q.mu.Unlock()
	span.SetAttributes(attribute.String("reviewhatch.outcome", status))
	if finished {
		s.changed()
	}
	if status != Resolved {
		return nil, nil
	}
	return answers, nil
}
