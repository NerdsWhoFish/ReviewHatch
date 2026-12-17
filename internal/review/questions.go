package review

import (
	"context"
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const (
	maxQuestionObservers = 32
	maxQuestionRecords   = 64
	questionHistoryTTL   = 2 * time.Minute
)

type NativeQuestionCall struct {
	TurnID    string `json:"turnId"`
	ToolUseID string `json:"toolUseId"`
	Async     bool   `json:"async,omitempty"`
}

type QuestionPrompt struct {
	ID       string           `json:"id"`
	Header   string           `json:"header"`
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options,omitempty"`
	IsOther  bool             `json:"isOther,omitempty"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type QuestionReply struct {
	ID       string `json:"id"`
	Header   string `json:"header"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type PublishQuestion func([]QuestionPrompt) <-chan map[string]string

type QuestionResolution struct {
	Resolved  bool
	Forwarded map[string]string
}

type questionAnswer struct {
	Revision string            `json:"revision"`
	Answers  map[string]string `json:"answers"`
}

type questionWatch struct {
	SessionID string
	NativeQuestionCall
}

type questionRecord struct {
	review    Review
	watch     questionWatch
	cancel    context.CancelFunc
	answers   chan map[string]string
	done      chan struct{}
	submitted bool
	forwarded bool
	expiry    *time.Timer
}

type liveQuestions struct {
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	workers sync.WaitGroup
	watches map[questionWatch]bool
	records map[string]*questionRecord
}

func newLiveQuestions() *liveQuestions {
	ctx, cancel := context.WithCancel(context.Background())
	return &liveQuestions{
		ctx: ctx, cancel: cancel, watches: make(map[questionWatch]bool),
		records: make(map[string]*questionRecord),
	}
}

func (q *liveQuestions) close() {
	q.mu.Lock()
	q.cancel()
	q.mu.Unlock()
	q.workers.Wait()
	q.mu.Lock()
	defer q.mu.Unlock()
	for id := range q.records {
		q.remove(id)
	}
}

func (q *liveQuestions) remove(id string) bool {
	record := q.records[id]
	if record == nil {
		return false
	}
	if record.expiry != nil {
		record.expiry.Stop()
	}
	delete(q.records, id)
	return true
}

func (q *liveQuestions) prune(now time.Time, addRecord bool) bool {
	var oldest *questionRecord
	removed := false
	for id, record := range q.records {
		if record.review.Status == Pending {
			continue
		}
		if now.Sub(record.review.UpdatedAt) >= questionHistoryTTL {
			q.remove(id)
			removed = true
		} else if oldest == nil || record.review.UpdatedAt.Before(oldest.review.UpdatedAt) {
			oldest = record
		}
	}
	if addRecord && len(q.records) >= maxQuestionRecords && oldest != nil {
		return q.remove(oldest.review.ID)
	}
	return removed
}

func (s *Service) questionObserverRequest(w http.ResponseWriter, r *http.Request, session Session) {
	var input NativeQuestionCall
	if decode(w, r, &input) {
		reply(w, nil, s.observeQuestion(session, input))
	}
}

func (s *Service) observeQuestion(session Session, call NativeQuestionCall) error {
	if s.ops.WatchQuestion == nil || session.Agent != "codex" {
		return ErrForbidden
	}
	if !validLabel(call.TurnID, 180) || !validLabel(call.ToolUseID, 180) {
		return ErrInvalid
	}
	q := s.questions
	key := questionWatch{SessionID: session.ID, NativeQuestionCall: call}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.watches[key] {
		return nil
	}
	for _, record := range q.records {
		if record.watch == key && record.review.Status == Dismissed {
			return nil
		}
	}
	if q.ctx.Err() != nil || len(q.watches) >= maxQuestionObservers {
		return ErrConflict
	}
	q.watches[key] = true
	q.workers.Add(1)
	go s.watchQuestion(session, key)
	return nil
}

func (s *Service) watchQuestion(session Session, key questionWatch) {
	q := s.questions
	defer q.workers.Done()
	ctx, cancel := context.WithTimeout(q.ctx, 30*time.Minute)
	defer cancel()
	ctx, span := s.ops.Tracer.Start(ctx, "review.question.observe")
	defer span.End()
	span.SetAttributes(attribute.Bool("reviewhatch.question.async", key.Async))
	// publish may run on a watcher goroutine; publishMu serializes it and the
	// assignment below happens under q.mu, which guards the later read.
	var record *questionRecord
	var publishMu sync.Mutex
	accepting := true
	resolution, err := s.ops.WatchQuestion(ctx, session, key.NativeQuestionCall, func(prompts []QuestionPrompt) <-chan map[string]string {
		publishMu.Lock()
		defer publishMu.Unlock()
		if !accepting || record != nil || !validQuestionPrompts(prompts) || s.reopenQuestionSession(ctx, session) != nil {
			return nil
		}
		q.mu.Lock()
		record = q.addRecord(session, key, cancel, "Codex question", prompts)
		created := record
		q.mu.Unlock()
		if created == nil {
			return nil
		}
		s.changed()
		s.notifyInbox(ctx)
		return created.answers
	})
	publishMu.Lock()
	accepting = false
	publishMu.Unlock()

	outcome := "unavailable"
	q.mu.Lock()
	delete(q.watches, key)
	finished := record != nil && record.review.Status == Pending
	if finished {
		outcome = "cancelled"
		status, reason := Cancelled, "The native question is no longer available."
		if resolution.Resolved && err == nil {
			outcome = "resolved"
			status, reason = Resolved, "The native question was resolved."
			s.recordQuestionReplies(record, resolution.Forwarded)
			span.SetAttributes(attribute.Bool("reviewhatch.question.forwarded", record.forwarded))
		}
		s.finishQuestionLocked(record, status, reason)
	} else if record != nil {
		outcome = record.review.Status
	}
	q.mu.Unlock()
	span.SetAttributes(attribute.String("reviewhatch.outcome", outcome))
	if finished {
		s.changed()
	}
}

func (q *liveQuestions) addRecord(session Session, key questionWatch, cancel context.CancelFunc, title string, prompts []QuestionPrompt) *questionRecord {
	now := time.Now().UTC()
	q.prune(now, true)
	if len(q.records) >= maxQuestionRecords {
		return nil
	}
	record := &questionRecord{
		review: Review{Summary: Summary{
			ID: rand.Text(), SessionID: session.ID, Revision: rand.Text(), Title: title,
			Kind: "question", Status: Pending, Mode: session.Mode, UpdatedAt: now,
		}, Questions: prompts},
		watch: key, cancel: cancel,
		answers: make(chan map[string]string, 1), done: make(chan struct{}),
	}
	q.records[record.review.ID] = record
	return record
}

func (s *Service) recordQuestionReplies(record *questionRecord, answers map[string]string) {
	record.forwarded = record.submitted && validQuestionAnswers(record.review.Questions, answers)
	if !record.forwarded || s.recentLimit == 0 {
		return
	}
	for _, prompt := range record.review.Questions {
		record.review.QuestionReplies = append(record.review.QuestionReplies, QuestionReply{
			ID: prompt.ID, Header: prompt.Header, Question: prompt.Question, Answer: answers[prompt.ID],
		})
	}
}

func (s *Service) finishQuestionLocked(record *questionRecord, status, reason string) {
	record.review.Status = status
	record.review.Reason = reason
	record.review.UpdatedAt = time.Now().UTC()
	record.review.Questions = nil
	record.review.AnswerStatus = ""
	select {
	case <-record.answers:
	default:
	}
	close(record.done)
	q, id := s.questions, record.review.ID
	record.expiry = time.AfterFunc(questionHistoryTTL, func() {
		q.mu.Lock()
		removed := q.remove(id)
		q.mu.Unlock()
		if removed {
			s.changed()
		}
	})
}

func (s *Service) reopenQuestionSession(ctx context.Context, session Session) error {
	return s.write(ctx, func(tx *bolt.Tx) error {
		current, err := get[Session](tx, sessions, session.ID)
		if err != nil {
			return err
		}
		if current.Credential != session.Credential {
			return ErrForbidden
		}
		if current.QuestionActivity && !current.Hidden {
			return nil
		}
		current.Hidden = false
		current.QuestionActivity = true
		return put(tx, sessions, current.ID, current)
	})
}

func (s *Service) questionSummaries() []Summary {
	q := s.questions
	if q == nil {
		return nil
	}
	q.mu.Lock()
	pruned := q.prune(time.Now(), false)
	summaries := make([]Summary, 0, len(q.records))
	for _, record := range q.records {
		summaries = append(summaries, record.review.Summary)
	}
	q.mu.Unlock()
	if pruned {
		s.changed()
	}
	return summaries
}

func (s *Service) question(id string) (Review, bool) {
	q := s.questions
	if q == nil {
		return Review{}, false
	}
	q.mu.Lock()
	pruned := q.prune(time.Now(), false)
	record, found := q.records[id]
	var item Review
	if found {
		item = record.review
	}
	q.mu.Unlock()
	if pruned {
		s.changed()
	}
	return item, found
}

func (s *Service) answerQuestionRequest(w http.ResponseWriter, r *http.Request) {
	var input questionAnswer
	if decode(w, r, &input) {
		item, err := s.answerQuestion(r.Context(), r.PathValue("id"), input)
		reply(w, item, err)
	}
}

func (s *Service) dismissQuestionRequest(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision string `json:"revision"`
	}
	if decode(w, r, &input) {
		item, err := s.dismissQuestion(r.Context(), r.PathValue("id"), input.Revision)
		reply(w, item, err)
	}
}

func (s *Service) dismissQuestion(ctx context.Context, id, revision string) (Review, error) {
	_, span := s.ops.Tracer.Start(ctx, "review.question.dismiss")
	defer span.End()
	item, changed, err := s.markQuestionDismissed(id, revision)
	recordChangeOutcome(span, changed, err)
	if changed {
		s.changed()
	}
	return item, err
}

func (s *Service) markQuestionDismissed(id, revision string) (Review, bool, error) {
	q := s.questions
	if q == nil {
		return Review{}, false, ErrNotFound
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	record := q.records[id]
	if record == nil {
		return Review{}, false, ErrNotFound
	}
	if record.review.Revision != revision {
		return Review{}, false, ErrConflict
	}
	if record.review.Status == Dismissed {
		return record.review, false, nil
	}
	if record.review.Status != Pending || record.submitted {
		return Review{}, false, ErrConflict
	}
	s.finishQuestionLocked(record, Dismissed, "You dismissed this question without sending an answer.")
	record.cancel()
	return record.review, true, nil
}

func (s *Service) answerQuestion(ctx context.Context, id string, input questionAnswer) (Review, error) {
	q := s.questions
	if q == nil {
		return Review{}, ErrConflict
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.question.answer")
	defer span.End()
	q.mu.Lock()
	record := q.records[id]
	if record == nil || record.review.Status != Pending || record.review.Revision != input.Revision || record.submitted {
		q.mu.Unlock()
		return Review{}, ErrConflict
	}
	if !validQuestionAnswers(record.review.Questions, input.Answers) {
		q.mu.Unlock()
		return Review{}, ErrInvalid
	}
	record.submitted = true
	record.review.AnswerStatus = "awaiting_confirmation"
	record.answers <- input.Answers
	q.mu.Unlock()
	s.changed()
	receipt, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case <-record.done:
		q.mu.Lock()
		item := record.review
		forwarded := record.forwarded
		q.mu.Unlock()
		if item.Status == Resolved && forwarded {
			span.SetAttributes(attribute.String("reviewhatch.outcome", "resolved"))
			return item, nil
		}
	case <-receipt.Done():
		if ctx.Err() == nil {
			q.mu.Lock()
			item := record.review
			forwarded := record.forwarded
			q.mu.Unlock()
			if item.Status == Pending {
				span.SetAttributes(attribute.String("reviewhatch.outcome", "awaiting_confirmation"))
				return item, errAnswerAwaitingConfirmation
			}
			if item.Status == Resolved && forwarded {
				span.SetAttributes(attribute.String("reviewhatch.outcome", "resolved"))
				return item, nil
			}
		}
	}
	span.SetAttributes(attribute.String("reviewhatch.outcome", "unconfirmed"))
	return Review{}, ErrConflict
}

func validQuestionPrompts(prompts []QuestionPrompt) bool {
	if len(prompts) == 0 || len(prompts) > 8 {
		return false
	}
	ids := make(map[string]bool, len(prompts))
	for _, prompt := range prompts {
		if !validLabel(prompt.ID, 100) || ids[prompt.ID] ||
			!validQuestionText(prompt.Header, 120) || !validQuestionText(prompt.Question, 4096) || len(prompt.Options) > 8 {
			return false
		}
		ids[prompt.ID] = true
		labels := make(map[string]bool, len(prompt.Options))
		for _, option := range prompt.Options {
			if !validQuestionText(option.Label, 300) || labels[option.Label] ||
				(option.Description != "" && !validQuestionText(option.Description, 1200)) {
				return false
			}
			labels[option.Label] = true
		}
	}
	return true
}

func validQuestionAnswers(prompts []QuestionPrompt, answers map[string]string) bool {
	if len(answers) != len(prompts) {
		return false
	}
	for _, prompt := range prompts {
		answer := answers[prompt.ID]
		if !validQuestionText(answer, 4096) {
			return false
		}
		if len(prompt.Options) != 0 && !prompt.IsOther &&
			!slices.ContainsFunc(prompt.Options, func(option QuestionOption) bool { return option.Label == answer }) {
			return false
		}
	}
	return true
}

func validQuestionText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && strings.TrimSpace(value) != ""
}
