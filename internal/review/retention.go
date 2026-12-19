package review

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const (
	DefaultHistoryRetentionDays = 30
	pruneBatchSize              = 256
	pruneInterval               = time.Hour
)

func (s *Service) historyRetention() time.Duration {
	days := DefaultHistoryRetentionDays
	if s.ops.HistoryRetentionDays != nil {
		days = max(0, *s.ops.HistoryRetentionDays)
	}
	return time.Duration(days) * 24 * time.Hour
}

// PruneHistory skips active reviews, undelivered feedback, and PR files,
// whose lifecycle belongs to the pull request progress record.
func (s *Service) PruneHistory(ctx context.Context, now time.Time) (int, error) {
	retention := s.historyRetention()
	if retention <= 0 {
		return 0, nil
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.history.prune")
	defer span.End()
	cutoff := now.Add(-retention)
	total := 0
	for {
		removed, err := s.pruneBatch(ctx, cutoff)
		total += removed
		if err != nil {
			span.SetStatus(codes.Error, "")
			span.SetAttributes(attribute.Int("reviewhatch.history.pruned", total))
			s.warnFailure(ctx, "Could not prune review history", err)
			return total, err
		}
		if removed < pruneBatchSize {
			break
		}
	}
	span.SetAttributes(attribute.Int("reviewhatch.history.pruned", total))
	if total > 0 {
		s.ops.Logger.InfoContext(ctx, "Pruned review history", "count", total)
		s.changed()
	}
	return total, nil
}

func (s *Service) pruneBatch(ctx context.Context, cutoff time.Time) (int, error) {
	removed := 0
	err := s.write(ctx, func(tx *bolt.Tx) error {
		undelivered := make(map[string]bool)
		if err := eachOpenDelivery(tx, func(item Delivery) error {
			undelivered[item.ReviewID] = true
			return nil
		}); err != nil {
			return err
		}
		expired := make(map[string]bool)
		if err := each(tx, reviewSummaries, func(item reviewIndex) error {
			if len(expired) < pruneBatchSize && item.Kind != GitHubPR && !activeReview(item.Status) &&
				item.UpdatedAt.Before(cutoff) && !undelivered[item.ID] &&
				!slices.ContainsFunc(item.AgentReviews, ReviewerResult.pending) {
				expired[item.ID] = true
			}
			return nil
		}); err != nil || len(expired) == 0 {
			return err
		}
		for id := range expired {
			for _, bucket := range [][]byte{reviews, reviewSummaries, activeReviews, openReviewerBatches} {
				if err := tx.Bucket(bucket).Delete([]byte(id)); err != nil {
					return err
				}
			}
		}
		var deliveryKeys [][]byte
		if err := each(tx, deliveries, func(item Delivery) error {
			if expired[item.ReviewID] {
				deliveryKeys = append(deliveryKeys, []byte(item.ID))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range deliveryKeys {
			if err := tx.Bucket(deliveries).Delete(key); err != nil {
				return err
			}
			if err := tx.Bucket(openDeliveries).Delete(key); err != nil {
				return err
			}
		}
		for _, bucket := range [][]byte{requests, detachedApprovals} {
			if err := deleteReferences(tx, bucket, expired); err != nil {
				return err
			}
		}
		removed = len(expired)
		return nil
	})
	return removed, err
}

// deleteReferences removes entries whose value is the JSON-encoded ID of a
// pruned review, so replays and retry notes cannot point at missing records.
func deleteReferences(tx *bolt.Tx, bucket []byte, ids map[string]bool) error {
	var keys [][]byte
	if err := tx.Bucket(bucket).ForEach(func(key, data []byte) error {
		var id string
		if json.Unmarshal(data, &id) == nil && ids[id] {
			keys = append(keys, append([]byte(nil), key...))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := tx.Bucket(bucket).Delete(key); err != nil {
			return err
		}
	}
	return nil
}
