package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/codes"
)

func (s *Service) write(ctx context.Context, mutate func(*bolt.Tx) error) error {
	_, span := s.ops.Tracer.Start(ctx, "review.storage.write")
	defer span.End()
	err := s.db.Update(mutate)
	if err != nil {
		span.SetStatus(codes.Error, "")
	}
	return err
}

var (
	errMissing          = errors.New("record not found")
	sessions            = []byte("sessions-v1")
	reviews             = []byte("reviews-v1")
	requests            = []byte("requests-v1")
	deliveries          = []byte("deliveries-v1")
	credentials         = []byte("credentials-v1")
	sessionKeys         = []byte("session-keys-v1")
	queuedNotes         = []byte("queued-notes-v1")
	detachedApprovals   = []byte("detached-approvals-v1")
	prProgress          = []byte("pull-requests-v1")
	prDiscussions       = []byte("pull-request-discussions-v2")
	prInboxDismissals   = []byte("pull-request-inbox-dismissals-v1")
	pendingTurnLint     = []byte("pending-turn-lint-v1")
	reviewerSelections  = []byte("reviewer-selections-v1")
	openReviewerBatches = []byte("open-reviewer-batches-v1")
	editQueues          = []byte("edit-queues-v1")
	editQueuePayloads   = []byte("edit-queue-payloads-v1")
	editQueueReceipts   = []byte("edit-queue-receipts-v1")

	// Derived indexes. Every write to reviews or deliveries maintains them so
	// the Inbox and delivery loop never decode file bodies or full history.
	reviewSummaries = []byte("review-summaries-v1")
	activeReviews   = []byte("active-reviews-v1")
	openDeliveries  = []byte("open-deliveries-v1")
)

func openStore(directory string) (*bolt.DB, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create review data directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("review data directory must be private to its owner")
	}
	filename := filepath.Join(directory, "reviews.db")
	if info, err := os.Lstat(filename); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("review database must be a private regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	db, err := bolt.Open(filename, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("open private review database: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{sessions, reviews, requests, deliveries, credentials, sessionKeys, queuedNotes, prProgress, prDiscussions, prInboxDismissals, pendingTurnLint} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		if err := initializeDetachedApprovals(tx); err != nil {
			return err
		}
		for _, name := range [][]byte{reviewerSelections, openReviewerBatches, editQueues, editQueuePayloads, editQueueReceipts} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return initializeIndexes(tx)
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// reviewIndex is the Inbox projection of a review: everything the list view
// and PR grouping need, without file contents, annotations, or findings.
type reviewIndex struct {
	Summary
	PullRequest *PullRequest `json:"pullRequest,omitempty"`
}

func activeReview(status string) bool {
	return status == Linting || status == Pending || status == Released
}

func indexReview(tx *bolt.Tx, item storedReview) error {
	index := tx.Bucket(openReviewerBatches)
	if item.ReviewerBatch != nil {
		entry := reviewerBatchIndex{
			QueuedAt: item.ReviewerBatch.QueuedAt, ReadyAt: item.ReviewerBatch.ReadyAt,
			ReviewID: item.ID, SessionID: item.SessionID, RuntimeID: item.ReviewerBatch.RuntimeID, Results: item.AgentReviews,
		}
		if err := put(tx, openReviewerBatches, item.ID, entry); err != nil {
			return err
		}
	} else if index.Get([]byte(item.ID)) != nil {
		if err := index.Delete([]byte(item.ID)); err != nil {
			return err
		}
	}
	if err := put(tx, reviewSummaries, item.ID, reviewIndex{Summary: inboxSummary(item.Review), PullRequest: item.PullRequest}); err != nil {
		return err
	}
	if activeReview(item.Status) {
		return tx.Bucket(activeReviews).Put([]byte(item.ID), []byte{})
	}
	return tx.Bucket(activeReviews).Delete([]byte(item.ID))
}

func indexDelivery(tx *bolt.Tx, item Delivery) error {
	if openDelivery(item) {
		return tx.Bucket(openDeliveries).Put([]byte(item.ID), []byte{})
	}
	return tx.Bucket(openDeliveries).Delete([]byte(item.ID))
}

// initializeIndexes builds the derived buckets once, in the same transaction
// that creates them, so an interrupted upgrade leaves no partial index.
func initializeIndexes(tx *bolt.Tx) error {
	if tx.Bucket(reviewSummaries) != nil {
		return nil
	}
	for _, name := range [][]byte{reviewSummaries, activeReviews, openDeliveries} {
		if _, err := tx.CreateBucketIfNotExists(name); err != nil {
			return err
		}
	}
	if err := each(tx, reviews, func(item storedReview) error { return indexReview(tx, item) }); err != nil {
		return err
	}
	return each(tx, deliveries, func(item Delivery) error { return indexDelivery(tx, item) })
}

func get[T any](tx *bolt.Tx, bucket []byte, key string) (T, error) {
	var item T
	data := tx.Bucket(bucket).Get([]byte(key))
	if data == nil {
		return item, errMissing
	}
	return item, json.Unmarshal(data, &item)
}

func put(tx *bolt.Tx, bucket []byte, key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return tx.Bucket(bucket).Put([]byte(key), data)
}

func each[T any](tx *bolt.Tx, bucket []byte, visit func(T) error) error {
	return tx.Bucket(bucket).ForEach(func(_, data []byte) error {
		var item T
		if err := json.Unmarshal(data, &item); err != nil {
			return err
		}
		return visit(item)
	})
}
