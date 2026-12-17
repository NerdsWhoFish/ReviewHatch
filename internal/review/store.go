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
	errMissing        = errors.New("record not found")
	sessions          = []byte("sessions-v1")
	reviews           = []byte("reviews-v1")
	requests          = []byte("requests-v1")
	deliveries        = []byte("deliveries-v1")
	credentials       = []byte("credentials-v1")
	sessionKeys       = []byte("session-keys-v1")
	queuedNotes       = []byte("queued-notes-v1")
	detachedApprovals = []byte("detached-approvals-v1")
	prProgress        = []byte("pull-requests-v1")
	prDiscussions     = []byte("pull-request-discussions-v2")
	prInboxDismissals = []byte("pull-request-inbox-dismissals-v1")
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
		for _, name := range [][]byte{sessions, reviews, requests, deliveries, credentials, sessionKeys, queuedNotes, prProgress, prDiscussions, prInboxDismissals} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return initializeDetachedApprovals(tx)
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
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
