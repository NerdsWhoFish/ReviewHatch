package review

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
)

func initializeDetachedApprovals(tx *bolt.Tx) error {
	if tx.Bucket(detachedApprovals) != nil {
		return nil
	}
	if _, err := tx.CreateBucket(detachedApprovals); err != nil {
		return err
	}
	latest := make(map[string]Summary)
	if err := each(tx, reviews, func(item storedReview) error {
		if !isDetachedApproval(item) {
			return nil
		}
		key := detachedApprovalKey(item.Review)
		previous := latest[key]
		if previous.ID == "" || item.UpdatedAt.After(previous.UpdatedAt) {
			latest[key] = item.Summary
		}
		return nil
	}); err != nil {
		return err
	}
	for key, item := range latest {
		if err := put(tx, detachedApprovals, key, item.ID); err != nil {
			return err
		}
	}
	return nil
}

func isDetachedApproval(item storedReview) bool {
	return item.Kind == "edit" && item.Detached && item.Status == Approved
}

func detachedApprovalKey(item Review) string {
	files := slices.Clone(item.Files)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return item.SessionID + ":" + proposalDigest(Proposal{Scope: item.Scope, Files: files})
}

func saveReviewDecision(tx *bolt.Tx, item storedReview) error {
	if err := saveReview(tx, item); err != nil {
		return err
	}
	if isDetachedApproval(item) {
		return put(tx, detachedApprovals, detachedApprovalKey(item.Review), item.ID)
	}
	return nil
}

func carryDetachedNotes(tx *bolt.Tx, item *Review) (int, error) {
	if len(item.Annotations) >= maxReviewAnnotations {
		return 0, nil
	}
	prefix := item.SessionID + ":"
	first, _ := tx.Bucket(detachedApprovals).Cursor().Seek([]byte(prefix))
	if !strings.HasPrefix(string(first), prefix) {
		return 0, nil
	}
	id, err := get[string](tx, detachedApprovals, detachedApprovalKey(*item))
	if errors.Is(err, errMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	source, err := get[storedReview](tx, reviews, id)
	if err != nil {
		return 0, err
	}
	type noteKey struct {
		author string
		Comment
	}
	seen := make(map[noteKey]bool, len(item.Annotations))
	for _, note := range item.Annotations {
		seen[noteKey{note.Author, note.Comment}] = true
	}
	before := len(item.Annotations)
	draftsBefore := len(item.HumanDrafts)
	for _, note := range source.Annotations {
		if len(item.Annotations) >= maxReviewAnnotations {
			break
		}
		key := noteKey{note.Author, note.Comment}
		if seen[key] {
			continue
		}
		seen[key] = true
		note.ID = rand.Text()
		item.Annotations = append(item.Annotations, note)
	}
	for _, note := range source.HumanDrafts {
		if len(item.Annotations)+len(item.HumanDrafts) >= maxReviewAnnotations {
			break
		}
		key := noteKey{"human", note.Comment}
		if !seen[key] {
			seen[key] = true
			item.HumanDrafts = append(item.HumanDrafts, note)
		}
	}
	return len(item.Annotations) - before + len(item.HumanDrafts) - draftsBefore, nil
}
