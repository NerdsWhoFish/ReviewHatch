package review

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const GitHubPR = "github-pr"

var (
	errPRLoad          = errors.New("GitHub pull request could not be loaded")
	errPRChanged       = errors.New("GitHub pull request changed while loading. Open it again to review the latest revision")
	errPRRequestUsed   = errors.New("use a fresh request ID to open or refresh this pull request")
	errPRStaleFeedback = errors.New("this review belongs to an earlier PR revision or agent session")
	prSHA              = regexp.MustCompile(`^[a-f0-9]{40}$`)
	prSegment          = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
)

type PRFileReview struct {
	Path     string `json:"path"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Status   string `json:"status"`
}

type PRSubmission struct {
	Head         string         `json:"head"`
	MergeBase    string         `json:"mergeBase"`
	Files        []PRFileReview `json:"files"`
	Carried      []PRFileReview `json:"carried"`
	DiscussionID string         `json:"discussionId,omitempty"`
}

func validPRSegment(name string) bool {
	return name != "." && name != ".." && prSegment.MatchString(name)
}

func (s *Service) SubmitPR(ctx context.Context, session Session, proposal Proposal) (PRSubmission, error) {
	if s.ops.LoadPR == nil {
		return PRSubmission{}, errPRLoad
	}
	ref, err := prsource.Parse(proposal.URL)
	if err != nil || !validLabel(proposal.RequestID, 180) ||
		len(proposal.Files) != 0 || len(proposal.Comments) != 0 || proposal.Scope != "" || proposal.Markdown != "" {
		return PRSubmission{}, ErrInvalid
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.pr.import")
	defer span.End()
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s/%s#%d", ref.Owner, ref.Repo, ref.Number)))
	lock := &s.prImportMu[int(hash[0])%len(s.prImportMu)]
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return PRSubmission{}, err
	}
	var receipt *PRSubmission
	err = s.db.View(func(tx *bolt.Tx) error {
		if _, err := s.prRequestOwner(tx, session); err != nil {
			return err
		}
		var err error
		receipt, err = s.replayPRReceipt(tx, session.ID, ref, proposal.RequestID)
		return err
	})
	if err != nil {
		recordChangeOutcome(span, false, err)
		return PRSubmission{}, err
	}
	if receipt != nil {
		span.SetAttributes(attribute.Bool("reviewhatch.pr.request_replayed", true))
		return *receipt, nil
	}
	revision, err := s.ops.LoadPR(ctx, proposal.URL)
	if err != nil {
		if errors.Is(err, prsource.ErrPrivate) {
			return PRSubmission{}, ErrForbidden
		}
		if errors.Is(err, prsource.ErrChanged) {
			return PRSubmission{}, errPRChanged
		}
		recordChangeOutcome(span, false, err)
		if errors.Is(err, prsource.ErrRateLimited) || errors.Is(err, prsource.ErrTimedOut) {
			return PRSubmission{}, err
		}
		return PRSubmission{}, errPRLoad
	}
	if !validPRRevision(ref, revision) {
		recordChangeOutcome(span, false, ErrInvalid)
		return PRSubmission{}, errPRLoad
	}
	key := pullRequestKey(revision.RepositoryID, revision.Ref.Number)
	state, result, newReviews, err := s.openPR(ctx, session, key, ref, proposal.RequestID, revision)
	recordChangeOutcome(span, newReviews, err)
	if err != nil {
		return PRSubmission{}, err
	}
	if state == nil {
		span.SetAttributes(attribute.Bool("reviewhatch.pr.request_replayed", true))
		return result, nil
	}
	span.SetAttributes(attribute.Int("reviewhatch.pr.files", len(result.Files)),
		attribute.Int("reviewhatch.pr.carried", len(result.Carried)),
		attribute.Bool("reviewhatch.pr.discussion_only", result.DiscussionID != ""))
	s.syncPRCheckpoint(ctx, key)
	s.changed()
	if newReviews {
		s.notifyInbox(ctx)
	}
	s.startPRWork(ctx, key, *state, revision, len(result.Files) != 0)
	return result, nil
}

func validPRRevision(ref prsource.Ref, revision prsource.Revision) bool {
	if revision.RepositoryID < 1 || !validPRSegment(revision.Ref.Owner) || !validPRSegment(revision.Ref.Repo) ||
		revision.Ref.Number != ref.Number || !strings.EqualFold(revision.Ref.Owner, ref.Owner) ||
		!strings.EqualFold(revision.Ref.Repo, ref.Repo) || !prSHA.MatchString(revision.Head) || !prSHA.MatchString(revision.MergeBase) ||
		len(revision.Files) > 3000 {
		return false
	}
	seen := make(map[string]bool, len(revision.Files))
	for _, file := range revision.Files {
		if !validatePath(file.Path) || !validLabel(file.Identity, 256) || seen[file.Path] ||
			(file.PreviousPath != "" && !validatePath(file.PreviousPath)) ||
			(file.Before == nil && file.After == nil && file.Limitation == "") {
			return false
		}
		seen[file.Path] = true
	}
	return true
}

func (s *Service) openPR(ctx context.Context, session Session, key string, requestRef prsource.Ref, requestID string, revision prsource.Revision) (*prState, PRSubmission, bool, error) {
	ref := revision.Ref
	state := prState{
		Version: 1, Owner: ref.Owner, Repo: ref.Repo, RepositoryID: revision.RepositoryID,
		Number: ref.Number, Head: revision.Head, MergeBase: revision.MergeBase,
		Snapshot:   revision.SnapshotKey(),
		Discussion: rand.Text(), Files: make(map[string]prEntry, len(revision.Files)),
	}
	state.SessionID = session.ID
	result := PRSubmission{Head: state.Head, MergeBase: state.MergeBase, Files: []PRFileReview{}, Carried: []PRFileReview{}}
	var created bool
	var replayed bool
	err := s.write(ctx, func(tx *bolt.Tx) error {
		owner, err := s.prRequestOwner(tx, session)
		if err != nil {
			return err
		}
		receipt, err := s.replayPRReceipt(tx, owner.ID, requestRef, requestID)
		if err != nil {
			return err
		}
		if receipt != nil {
			result, replayed = *receipt, true
			return nil
		}
		previous, err := get[prState](tx, prProgress, key)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		for _, file := range revision.Files {
			old := previous.Files[file.Path]
			if old.Identity == file.Identity && (old.Status == Approved || old.Status == Denied) {
				item, err := get[storedReview](tx, reviews, old.ID)
				if err != nil {
					return err
				}
				if s.prReviewAllowed(item.Review) {
					state.Files[file.Path] = old
					result.Carried = append(result.Carried, old.PRFileReview)
					continue
				}
			}
			item, reused, err := openPRFile(tx, owner, state, previous, old, revision, file)
			if err != nil {
				return err
			}
			created = created || !reused
			entry := PRFileReview{Path: file.Path, ID: item.ID, Revision: item.Revision, Status: item.Status}
			state.Files[file.Path] = prEntry{PRFileReview: entry, Identity: file.Identity}
			result.Files = append(result.Files, entry)
		}
		for path, old := range previous.Files {
			if old.Status != Pending || old.ID == state.Files[path].ID {
				continue
			}
			item, err := get[storedReview](tx, reviews, old.ID)
			if err != nil {
				return err
			}
			item.Status, item.Reason = Stale, "This pull request file review was superseded."
			if err := saveReview(tx, item); err != nil {
				return err
			}
		}
		if len(result.Files) == 0 {
			result.DiscussionID, err = openPRDiscussion(tx, owner, state, previous, revision)
			if err != nil {
				return err
			}
			state.DiscussionID = result.DiscussionID
		}
		if owner.Hidden {
			owner.Hidden = false
			if err := put(tx, sessions, owner.ID, owner); err != nil {
				return err
			}
		}
		discussion, err := get[prDiscussion](tx, prDiscussions, state.Snapshot)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		discussion.Status = "loading"
		if err := put(tx, prDiscussions, state.Snapshot, discussion); err != nil {
			return err
		}
		if err := put(tx, prProgress, key, state); err != nil {
			return err
		}
		if err := tx.Bucket(prInboxDismissals).Delete([]byte(prInboxKey(s.sessionThreadKey(owner), key))); err != nil {
			return err
		}
		return put(tx, requests, prReceiptKey(owner.ID, requestID), prReceipt{
			Ref: requestRef, Source: prSource(revision), Response: result,
		})
	})
	if replayed {
		return nil, result, false, err
	}
	return &state, result, created, err
}

func openPRFile(tx *bolt.Tx, owner Session, state, previous prState, old prEntry,
	revision prsource.Revision, file prsource.File) (storedReview, bool, error) {
	var earlier storedReview
	if state.Snapshot == previous.Snapshot && old.Identity == file.Identity && old.Status == Pending {
		var err error
		earlier, err = get[storedReview](tx, reviews, old.ID)
		if err != nil {
			return storedReview{}, false, err
		}
		if earlier.SessionID == owner.ID && earlier.PullRequest != nil {
			return earlier, true, nil
		}
	}
	pr := prSource(revision)
	pr.URL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", state.Owner, state.Repo, state.Number)
	pr.Head, pr.MergeBase = state.Head, state.MergeBase
	pr.Path, pr.PreviousPath = file.Path, file.PreviousPath
	pr.Limitation, pr.SnapshotKey = file.Limitation, state.Snapshot
	item := storedReview{Review: Review{
		Summary: Summary{ID: rand.Text(), SessionID: owner.ID, Revision: tokenDigest(state.Snapshot + ":" + file.Identity + ":" + file.Path),
			Title: fmt.Sprintf("%s/%s#%d · %s", state.Owner, state.Repo, state.Number, file.Path),
			Kind:  GitHubPR, Status: Pending, Mode: NonBlocking},
		PullRequest: &pr, Files: []File{}, Annotations: []Annotation{}, Findings: []Finding{},
	}}
	if file.Before != nil || file.After != nil {
		item.Files = []File{{Path: file.Path, Before: file.Before, After: file.After}}
	}
	if earlier.PullRequest != nil {
		item.PullRequest.NavigationReady = earlier.PullRequest.NavigationReady
		item.PullRequest.ToolError = earlier.PullRequest.ToolError
		item.Findings = earlier.Findings
	}
	return item, false, saveReview(tx, item)
}

func openPRDiscussion(tx *bolt.Tx, owner Session, state, previous prState, revision prsource.Revision) (string, error) {
	if previous.DiscussionID != "" && previous.Snapshot == state.Snapshot && previous.SessionID == owner.ID {
		item, err := get[storedReview](tx, reviews, previous.DiscussionID)
		if err != nil {
			return "", err
		}
		// Bring the refreshed discussion back to the top of recent activity.
		return item.ID, saveReview(tx, item)
	}
	pr := prSource(revision)
	pr.URL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", state.Owner, state.Repo, state.Number)
	pr.Head, pr.MergeBase, pr.SnapshotKey = state.Head, state.MergeBase, state.Snapshot
	pr.DiscussionOnly = true
	item := storedReview{Review: Review{
		Summary: Summary{ID: rand.Text(), SessionID: owner.ID, Revision: state.Snapshot,
			Title: fmt.Sprintf("%s/%s#%d · GitHub discussion", state.Owner, state.Repo, state.Number),
			Kind:  GitHubPR, Status: Open, Mode: NonBlocking},
		PullRequest: &pr, Files: []File{}, Annotations: []Annotation{}, Findings: []Finding{},
	}}
	return item.ID, saveReview(tx, item)
}

func (s *Service) prReviewAllowed(item Review) bool {
	if pr := item.PullRequest; pr != nil {
		allow := s.ops.AuthorizePrivatePR
		if pr.Private && (allow == nil || !allow(pr.Owner, pr.Repo)) {
			return false
		}
		if head := pr.PrivateHead; head != nil && (allow == nil || !allow(head.Owner, head.Repo)) {
			return false
		}
	}
	return true
}

// PRQuestionEvent identifies feedback sent while a PR file is awaiting review.
const PRQuestionEvent = "pr_question"

func (state prState) allowsFeedback(item Review) bool {
	pr := item.PullRequest
	return !pr.DiscussionOnly && (item.Status == Pending || item.Status == Approved || item.Status == Denied) &&
		state.Files[pr.Path].ID == item.ID && pr.SnapshotKey == state.Snapshot &&
		(state.SessionID == "" || state.SessionID == item.SessionID)
}

func (s *Service) decidePR(tx *bolt.Tx, item *storedReview, decision Decision) (string, error) {
	pr := item.PullRequest
	key := pullRequestKey(pr.RepositoryID, pr.Number)
	state, err := get[prState](tx, prProgress, key)
	if err != nil {
		return "", err
	}
	entry := state.Files[pr.Path]
	if entry.ID != item.ID || item.Status == Stale || item.Status == Dismissed {
		return "", ErrConflict
	}
	owner, err := get[Session](tx, sessions, item.SessionID)
	if err != nil {
		return "", err
	}
	if prInboxDismissed(tx, s.sessionThreadKey(owner), pr) {
		return "", ErrConflict
	}
	switch decision.Action {
	case "approve", "request_changes":
		if item.Status != Pending {
			return "", ErrConflict
		}
		item.Status = Approved
		if decision.Action == "request_changes" {
			item.Status = Denied
		}
	case "ask_agent":
		if item.Status != Pending {
			return "", ErrConflict
		}
		if len(decision.Comments) == 0 {
			return "", ErrInvalid
		}
		if !state.allowsFeedback(item.Review) {
			return "", errPRStaleFeedback
		}
		if err := queueFeedback(tx, &item.Review, PRQuestionEvent, decision.Comments); err != nil {
			return "", err
		}
		return "", saveReview(tx, *item)
	case "feedback":
		if (item.Status != Approved && item.Status != Denied) || len(decision.Comments) == 0 {
			return "", ErrInvalid
		}
		if !state.allowsFeedback(item.Review) {
			return "", errPRStaleFeedback
		}
	default:
		return "", ErrInvalid
	}
	item.Reason = fmt.Sprintf("Pull request %s at %s, file %s. Local decision: %s.", pr.URL, pr.Head, pr.Path, item.Status)
	entry.Status = item.Status
	state.Files[pr.Path] = entry
	if err := queueFeedback(tx, &item.Review, "feedback", decision.Comments); err != nil {
		return "", err
	}
	if err := saveReview(tx, *item); err != nil {
		return "", err
	}
	return key, put(tx, prProgress, key, state)
}
