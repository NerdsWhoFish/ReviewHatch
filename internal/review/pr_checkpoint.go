package review

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	bolt "go.etcd.io/bbolt"
)

type prEntry struct {
	PRFileReview
	Identity string `json:"identity"`
}

type prState struct {
	Version      int                `json:"version"`
	Owner        string             `json:"owner"`
	Repo         string             `json:"repo"`
	RepositoryID int64              `json:"repositoryId"`
	Number       int                `json:"number"`
	SessionID    string             `json:"sessionId,omitempty"`
	Head         string             `json:"head"`
	MergeBase    string             `json:"mergeBase"`
	Snapshot     string             `json:"snapshot"`
	Discussion   string             `json:"discussionGeneration"`
	DiscussionID string             `json:"discussionId,omitempty"`
	Files        map[string]prEntry `json:"files"`
}

func pullRequestKey(repositoryID int64, number int) string {
	return strconv.FormatInt(repositoryID, 10) + ":" + strconv.Itoa(number)
}

func (s *Service) syncPRCheckpoint(ctx context.Context, key string) {
	if s.ops.PRProgressDir == "" {
		return
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.pr.checkpoint")
	defer span.End()
	s.prCheckpointMu.Lock()
	defer s.prCheckpointMu.Unlock()
	var state prState
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		state, err = get[prState](tx, prProgress, key)
		return err
	})
	if err == nil {
		err = writePRCheckpoint(s.ops.PRProgressDir, state)
	}
	recordChangeOutcome(span, err == nil, err)
	if err != nil {
		s.ops.Logger.WarnContext(ctx, "Could not update pull request review checkpoint")
	}
}

func writePRCheckpoint(base string, state prState) error {
	if !validPRSegment(state.Owner) || !validPRSegment(state.Repo) || state.Number < 1 {
		return ErrInvalid
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(base)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("pull request checkpoint directory must be private")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	dir := filepath.Join(strings.ToLower(state.Owner), strings.ToLower(state.Repo))
	if err := root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, parent := range []string{strings.ToLower(state.Owner), dir} {
		info, err := root.Lstat(parent)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return errors.New("pull request checkpoint path must be private")
		}
	}
	destination := filepath.Join(dir, strconv.Itoa(state.Number)+".JSON")
	temporary := filepath.Join(dir, ".checkpoint-"+rand.Text())
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(temporary) }()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(state), file.Sync(), file.Close()); err != nil {
		return err
	}
	return root.Rename(temporary, destination)
}
