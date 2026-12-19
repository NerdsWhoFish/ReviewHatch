package review

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const (
	nativeEditBatchWindow = 225 * time.Millisecond
	maxNativeBatchMembers = 16
	maxNativeBatchFiles   = 256
	maxNativeBatchBytes   = 8 << 20
)

type nativeEditBatchKey struct {
	session string
	turn    string
	scope   string
	mode    string
}

type nativeEditBatch struct {
	id      string
	members []*nativeEditWaiter
	paths   map[string]bool
	bytes   int
}

type nativeEditWaiter struct {
	ctx      context.Context
	proposal Proposal
	result   chan nativeEditResult
}

type nativeEditResult struct {
	verdict Verdict
	err     error
}

type nativeProposalMember struct {
	requestID string
	digest    string
	applyID   string
	noteKey   string
	paths     []string
}

type nativeApplyMember struct {
	RequestID string       `json:"requestId"`
	Digest    string       `json:"digest"`
	ApplyID   string       `json:"applyId"`
	Paths     []string     `json:"paths"`
	Reported  bool         `json:"reported,omitempty"`
	Applied   bool         `json:"applied,omitempty"`
	Details   *Application `json:"details,omitempty"`
}

func (s *Service) submitNativeEdit(ctx context.Context, session Session, proposal Proposal) (Verdict, error) {
	if proposal.Kind != "edit" || session.Agent != "codex" ||
		!validLabel(proposal.NativeTurnID, 180) || !s.sessionAuthorized(session) {
		return s.submitPrepared(ctx, session, proposal)
	}
	if err := ctx.Err(); err != nil {
		return Verdict{}, err
	}
	var existing bool
	if err := s.db.View(func(tx *bolt.Tx) error {
		existing = tx.Bucket(requests).Get([]byte(session.ID+":"+proposal.RequestID)) != nil
		return nil
	}); err != nil {
		return Verdict{}, err
	}
	if existing {
		return s.submitPrepared(ctx, session, proposal)
	}

	request := &nativeEditWaiter{ctx: ctx, proposal: proposal, result: make(chan nativeEditResult, 1)}
	key := nativeEditBatchKey{session: session.ID, turn: proposal.NativeTurnID, scope: proposal.Scope, mode: session.Mode}
	s.nativeBatchMu.Lock()
	batch := s.nativeEditBatches[key]
	start := batch == nil
	if start {
		batch = &nativeEditBatch{id: rand.Text(), paths: make(map[string]bool)}
	}
	for _, member := range batch.members {
		if member.proposal.RequestID == proposal.RequestID {
			s.nativeBatchMu.Unlock()
			return Verdict{}, ErrConflict
		}
	}
	for _, file := range proposal.Files {
		fileKey := reviewpath.PortableKey(file.Path)
		for path := range batch.paths {
			if path == fileKey || strings.HasPrefix(path, fileKey+"/") || strings.HasPrefix(fileKey, path+"/") {
				s.nativeBatchMu.Unlock()
				return Verdict{}, ErrConflict
			}
		}
	}
	bytes := nativeProposalBytes(proposal)
	if len(batch.members) >= maxNativeBatchMembers || len(batch.paths)+len(proposal.Files) > maxNativeBatchFiles ||
		batch.bytes+bytes > maxNativeBatchBytes {
		s.nativeBatchMu.Unlock()
		return s.submitPrepared(ctx, session, proposal)
	}
	if start {
		s.reviewWorkMu.Lock()
		if s.reviewContext.Err() != nil {
			s.reviewWorkMu.Unlock()
			s.nativeBatchMu.Unlock()
			return Verdict{}, context.Canceled
		}
		s.reviewWorkers.Add(1)
		s.reviewWorkMu.Unlock()
		if s.nativeEditBatches == nil {
			s.nativeEditBatches = make(map[nativeEditBatchKey]*nativeEditBatch)
			s.nativeQueuedEdits = make(map[string]Review)
		}
		s.nativeEditBatches[key] = batch
	}
	batch.members = append(batch.members, request)
	batch.bytes += bytes
	for _, file := range proposal.Files {
		batch.paths[reviewpath.PortableKey(file.Path)] = true
	}
	queued := s.nativeQueuedEdits[batch.id]
	if start {
		queued = Review{Summary: Summary{
			ID: batch.id, SessionID: session.ID, Title: proposal.Title, Subagent: proposal.Subagent,
			Kind: "edit", Status: Linting, Mode: session.Mode, CheckStage: editStageQueued,
		}, Scope: proposal.Scope}
	} else {
		queued.Title = parallelEditTitle(len(batch.members))
		if queued.Subagent != proposal.Subagent {
			queued.Subagent = ""
		}
	}
	queued.UpdatedAt = time.Now().UTC()
	queued.Files = append(slices.Clone(queued.Files), proposal.Files...)
	s.nativeQueuedEdits[batch.id] = queued
	s.nativeBatchMu.Unlock()
	s.changed()
	if start {
		go s.runNativeEditBatch(ctx, key, session, batch)
	}

	select {
	case <-ctx.Done():
		return Verdict{}, ctx.Err()
	case result := <-request.result:
		return result.verdict, result.err
	}
}

func nativeProposalBytes(proposal Proposal) int {
	var size int
	for _, file := range proposal.Files {
		for _, content := range []*string{file.Before, file.After} {
			if content != nil {
				size += len(*content)
			}
		}
	}
	return size
}

func (s *Service) runNativeEditBatch(leader context.Context, key nativeEditBatchKey, session Session, batch *nativeEditBatch) {
	defer s.reviewWorkers.Done()
	defer s.clearNativeQueuedEdit(batch.id)
	_, span := s.ops.Tracer.Start(leader, "review.edit.collect")
	timer := time.NewTimer(nativeEditBatchWindow)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.reviewContext.Done():
	}
	s.nativeBatchMu.Lock()
	delete(s.nativeEditBatches, key)
	members := slices.DeleteFunc(batch.members, func(member *nativeEditWaiter) bool { return member.ctx.Err() != nil })
	s.nativeBatchMu.Unlock()
	span.SetAttributes(attribute.Int("reviewhatch.edit.batch_size", len(members)))
	span.End()
	if len(members) == 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.WithoutCancel(members[0].ctx))
	defer cancel()
	defer context.AfterFunc(s.reviewContext, cancel)()
	for _, member := range members {
		defer context.AfterFunc(member.ctx, cancel)()
		if member.ctx.Err() != nil {
			cancel()
		}
	}
	if s.reviewContext.Err() != nil {
		cancel()
	}

	proposal := members[0].proposal
	var err error
	if len(members) > 1 {
		proposal, err = combineNativeEdits(members)
	}
	proposal.queuedReviewID = batch.id
	var verdict Verdict
	if err == nil {
		verdict, err = s.submitPrepared(ctx, session, proposal)
	}
	for i, member := range members {
		result := nativeEditResult{verdict: verdict, err: err}
		if result.verdict.Released && len(proposal.nativeMembers) != 0 {
			result.verdict.ApplyMember = proposal.nativeMembers[i].applyID
		}
		member.result <- result
	}
}

func (s *Service) queuedNativeEdit(id string) Review {
	s.nativeBatchMu.Lock()
	defer s.nativeBatchMu.Unlock()
	return s.nativeQueuedEdits[id]
}

func (s *Service) queuedNativeSummaries() []Summary {
	s.nativeBatchMu.Lock()
	defer s.nativeBatchMu.Unlock()
	items := make([]Summary, 0, len(s.nativeQueuedEdits))
	for _, item := range s.nativeQueuedEdits {
		items = append(items, item.Summary)
	}
	return items
}

func (s *Service) clearNativeQueuedEdit(id string) {
	s.nativeBatchMu.Lock()
	_, present := s.nativeQueuedEdits[id]
	delete(s.nativeQueuedEdits, id)
	s.nativeBatchMu.Unlock()
	if present {
		s.changed()
	}
}

func parallelEditTitle(size int) string {
	return fmt.Sprintf("Review %d parallel edits", size)
}

func combineNativeEdits(members []*nativeEditWaiter) (Proposal, error) {
	combined := members[0].proposal
	combined.RequestID = rand.Text()
	combined.Title = parallelEditTitle(len(members))
	combined.PayloadDigest, combined.NoteKey = "", ""
	combined.Files, combined.Comments = nil, nil
	for _, member := range members {
		proposal := member.proposal
		for _, comment := range proposal.Comments {
			if !ValidComment(Review{Files: proposal.Files}, comment) {
				return Proposal{}, ErrInvalid
			}
		}
		original := nativeProposalMember{
			requestID: proposal.RequestID, digest: proposalDigest(proposal),
			applyID: rand.Text(), noteKey: proposal.NoteKey,
		}
		for _, file := range proposal.Files {
			original.paths = append(original.paths, file.Path)
		}
		if combined.Subagent != proposal.Subagent {
			combined.Subagent = ""
		}
		combined.ReserveFeedback = combined.ReserveFeedback || proposal.ReserveFeedback
		combined.Files = append(combined.Files, proposal.Files...)
		combined.Comments = append(combined.Comments, proposal.Comments...)
		combined.nativeMembers = append(combined.nativeMembers, original)
	}
	return combined, nil
}

func proposalMatchesReview(item storedReview, requestID, revision string) bool {
	if item.Revision == revision {
		return true
	}
	return slices.ContainsFunc(item.ApplyMembers, func(member nativeApplyMember) bool {
		return member.RequestID == requestID && member.Digest == revision
	})
}

func linkNativeBatchMembers(tx *bolt.Tx, sessionID string, p Proposal, item *storedReview) error {
	for _, member := range p.nativeMembers {
		key := sessionID + ":" + member.requestID
		if tx.Bucket(requests).Get([]byte(key)) != nil {
			return ErrConflict
		}
		if err := put(tx, requests, key, item.ID); err != nil {
			return err
		}
		item.ApplyMembers = append(item.ApplyMembers, nativeApplyMember{
			RequestID: member.requestID, Digest: member.digest, ApplyID: member.applyID, Paths: member.paths,
		})
	}
	return nil
}

func attachBatchNotes(tx *bolt.Tx, item *Review, members []nativeProposalMember) (attached, invalid int, err error) {
	for _, member := range members {
		if member.noteKey == "" {
			continue
		}
		part := *item
		part.Files = nativeMemberFiles(item.Files, member.paths)
		count, rejected, err := attachQueuedNotes(tx, &part, member.noteKey)
		if err != nil {
			return attached, invalid, err
		}
		item.Annotations = part.Annotations
		attached += count
		invalid += rejected
	}
	return attached, invalid, nil
}

func nativeMemberFiles(files []File, paths []string) []File {
	part := make([]File, 0, len(paths))
	for _, file := range files {
		if slices.Contains(paths, file.Path) {
			part = append(part, file)
		}
	}
	return part
}

func recordNativeBatchApplication(tx *bolt.Tx, item storedReview, applied bool, details Application) error {
	index := slices.IndexFunc(item.ApplyMembers, func(member nativeApplyMember) bool {
		return member.ApplyID == details.ApplyMember
	})
	if index < 0 {
		return ErrInvalid
	}
	member := &item.ApplyMembers[index]
	if !details.valid(nativeMemberFiles(item.Files, member.Paths), applied) {
		return ErrInvalid
	}
	if member.Reported {
		if member.Applied != applied {
			return ErrConflict
		}
		return nil
	}
	if item.Status != Released {
		return ErrConflict
	}
	member.Reported, member.Applied = true, applied
	details.ApplyMember = ""
	member.Details = &details
	var application Application
	completed, succeeded := true, true
	for _, entry := range item.ApplyMembers {
		completed = completed && entry.Reported
		succeeded = succeeded && entry.Applied
		application.Failed = application.Failed || (entry.Reported && !entry.Applied)
		if entry.Details != nil {
			application.Files = append(application.Files, entry.Details.Files...)
			application.InputChanged = application.InputChanged || entry.Details.InputChanged
		}
	}
	item.Application = &application
	if completed {
		item.Status = ApplyFailed
		if succeeded {
			item.Status = Applied
		}
		item.Handoff = ""
	}
	return saveReview(tx, item)
}
