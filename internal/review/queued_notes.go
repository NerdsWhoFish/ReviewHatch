package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	queuedNoteTTL     = 30 * time.Minute
	maxQueuedNotes    = 256
	maxQueuedPerPatch = 32
)

var errNoteQueueFull = errors.New("queued note limit reached")

type QueuedNote struct {
	PatchKey string  `json:"patchKey,omitempty"`
	Queue    bool    `json:"queue,omitempty"`
	Comment  Comment `json:"comment"`
}

type storedQueuedNote struct {
	Comment   Comment   `json:"comment"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Service) canQueueNotes(session Session) bool {
	return session.Agent == "codex" && s.sessionAuthorized(session)
}

func (s *Service) queueNoteRequest(w http.ResponseWriter, r *http.Request, session Session) {
	if session.Agent != "codex" && session.Agent != "claude" {
		reply(w, nil, ErrForbidden)
		return
	}
	var note QueuedNote
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if decode(w, r, &note) {
		reply(w, nil, s.queueNote(r.Context(), session, note))
	}
}

func (s *Service) queueNote(ctx context.Context, session Session, note QueuedNote) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.notes.queue")
	defer span.End()
	note.Comment.Body = strings.TrimSpace(note.Comment.Body)
	if !validQueuedComment(note.Comment) ||
		(note.Queue && (note.PatchKey != "" || note.Comment.Path != "")) ||
		(!note.Queue && !validNotePatchKey(note.PatchKey)) {
		recordChangeOutcome(span, false, ErrInvalid)
		return ErrInvalid
	}
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		current, err := authorizedSessionRecord(tx, session)
		if err != nil {
			return err
		}
		now := time.Now()
		if note.Queue {
			owner, err := s.editQueueOwner(tx, current)
			if err != nil {
				return err
			}
			queue, err := get[storedEditQueue](tx, editQueues, s.sessionThreadKey(owner))
			if err != nil {
				return err
			}
			switch {
			case queue.OwnerID != owner.ID:
				return errEditQueueProject
			case !queue.visible(now):
				return errEditQueueExpired
			case queue.Status != queueHolding:
				return errEditQueueBusy
			}
			note.PatchKey = editQueueNoteKey(queue.ID)
		} else if !s.canQueueNotes(current) {
			return ErrForbidden
		}
		count, err := pruneQueuedNotes(tx, now)
		if err != nil {
			return err
		}
		key := queuedNoteKey(session.ID, note.PatchKey)
		notes, err := get[[]storedQueuedNote](tx, queuedNotes, key)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		if slices.ContainsFunc(notes, func(entry storedQueuedNote) bool { return entry.Comment == note.Comment }) {
			return nil
		}
		if count >= maxQueuedNotes || len(notes) >= maxQueuedPerPatch {
			return errNoteQueueFull
		}
		changed = true
		return put(tx, queuedNotes, key, append(notes, storedQueuedNote{Comment: note.Comment, ExpiresAt: now.Add(queuedNoteTTL)}))
	})
	recordChangeOutcome(span, changed, err)
	return err
}

func validNotePatchKey(key string) bool {
	return len(key) == 2*sha256.Size && !strings.ContainsFunc(key, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	})
}

func validQueuedComment(comment Comment) bool {
	if !validCommentBody(comment.Body) || strings.ContainsRune(comment.Body, 0) {
		return false
	}
	if comment.Path == "" {
		return validAnchor(Review{}, comment)
	}
	return len(comment.Path) <= 4096 && validatePath(comment.Path) &&
		(comment.Side == "old" || comment.Side == "new") && comment.Line > 0 &&
		(comment.EndLine == 0 || comment.EndLine >= comment.Line)
}

func queuedNoteKey(sessionID, patchKey string) string {
	return sessionID + ":" + patchKey
}

func pruneQueuedNotes(tx *bolt.Tx, now time.Time) (int, error) {
	var count int
	changed := map[string][]storedQueuedNote{}
	bucket := tx.Bucket(queuedNotes)
	if err := bucket.ForEach(func(key, value []byte) error {
		var notes []storedQueuedNote
		if err := json.Unmarshal(value, &notes); err != nil {
			return err
		}
		initial := len(notes)
		notes = slices.DeleteFunc(notes, func(note storedQueuedNote) bool { return !note.ExpiresAt.After(now) })
		if len(notes) != initial {
			changed[string(key)] = notes
		}
		count += len(notes)
		return nil
	}); err != nil {
		return 0, err
	}
	for key, notes := range changed {
		var err error
		if len(notes) == 0 {
			err = bucket.Delete([]byte(key))
		} else {
			err = put(tx, queuedNotes, key, notes)
		}
		if err != nil {
			return 0, err
		}
	}
	return count, nil
}

func attachQueuedNotes(tx *bolt.Tx, item *Review, patchKey string) (attached, invalid int, err error) {
	key := queuedNoteKey(item.SessionID, patchKey)
	notes, err := get[[]storedQueuedNote](tx, queuedNotes, key)
	if errors.Is(err, errMissing) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	now := time.Now()
	var comments []Comment
	for _, note := range notes {
		if !note.ExpiresAt.After(now) {
			continue
		}
		if !ValidComment(*item, note.Comment) {
			invalid++
			continue
		}
		if !slices.ContainsFunc(item.Annotations, func(annotation Annotation) bool {
			return annotation.Author == "agent" && annotation.Comment == note.Comment
		}) {
			comments = append(comments, note.Comment)
		}
	}
	if err := addAnnotations(item, "agent", comments); err != nil {
		return 0, invalid, err
	}
	return len(comments), invalid, tx.Bucket(queuedNotes).Delete([]byte(key))
}
