package review

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
)

type HumanDraftNote struct {
	ID string `json:"id"`
	Comment
}

func (s *Service) humanDraftNoteRequest(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision string          `json:"revision"`
		ID       string          `json:"id"`
		Comment  json.RawMessage `json:"comment"`
	}
	if !decode(w, r, &input) {
		return
	}
	var comment *Comment
	if err := json.Unmarshal(input.Comment, &comment); err != nil {
		reply(w, nil, ErrInvalid)
		return
	}
	reply(w, nil, s.saveHumanDraft(r.Context(), r.PathValue("id"), input.Revision, input.ID, comment))
}

func (s *Service) saveHumanDraft(ctx context.Context, reviewID, revision, noteID string, comment *Comment) error {
	if !validLabel(noteID, 80) {
		return ErrInvalid
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.human_draft.save")
	defer span.End()
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		item, err := s.visibleReview(tx, reviewID)
		if err != nil {
			return err
		}
		if item.Kind != "edit" || item.Revision != revision {
			return ErrConflict
		}
		switch item.Status {
		case Pending, Released, Applied, ApplyFailed, Approved, Denied:
		default:
			return ErrConflict
		}
		index := slices.IndexFunc(item.HumanDrafts, func(note HumanDraftNote) bool { return note.ID == noteID })
		if comment == nil {
			if index < 0 {
				return nil
			}
			item.HumanDrafts = slices.Delete(item.HumanDrafts, index, index+1)
		} else {
			trimmed := *comment
			trimmed.Body = strings.TrimSpace(trimmed.Body)
			if !ValidComment(item.Review, trimmed) {
				return ErrInvalid
			}
			note := HumanDraftNote{ID: noteID, Comment: trimmed}
			if index < 0 {
				if len(item.HumanDrafts) >= 200 || len(item.HumanDrafts)+len(item.Annotations) >= maxReviewAnnotations {
					return ErrInvalid
				}
				item.HumanDrafts = append(item.HumanDrafts, note)
			} else if item.HumanDrafts[index] != note {
				item.HumanDrafts[index] = note
			} else {
				return nil
			}
		}
		changed = true
		// A draft changes the review detail without moving the Inbox entry.
		return storeReview(tx, item)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func humanDraftComments(item Review) []Comment {
	comments := make([]Comment, 0, len(item.HumanDrafts))
	for _, note := range item.HumanDrafts {
		comments = append(comments, note.Comment)
	}
	return comments
}

func consumeHumanDrafts(item *Review, comments []Comment) {
	if len(item.HumanDrafts) == 0 || len(comments) == 0 {
		return
	}
	// The operator might have saved notes in another tab after opening the
	// decision form. Consume only notes actually included in the submission.
	consumed := make(map[Comment]int, len(comments))
	for _, comment := range comments {
		comment.Body = strings.TrimSpace(comment.Body)
		consumed[comment]++
	}
	item.HumanDrafts = slices.DeleteFunc(item.HumanDrafts, func(note HumanDraftNote) bool {
		if consumed[note.Comment] == 0 {
			return false
		}
		consumed[note.Comment]--
		return true
	})
}
