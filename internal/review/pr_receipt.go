package review

import (
	"errors"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	bolt "go.etcd.io/bbolt"
)

type prReceipt struct {
	Ref      prsource.Ref `json:"ref"`
	Source   PullRequest  `json:"source"`
	Response PRSubmission `json:"response"`
}

func prSource(revision prsource.Revision) PullRequest {
	return PullRequest{
		Owner: revision.Ref.Owner, Repo: revision.Ref.Repo, Number: revision.Ref.Number,
		RepositoryID: revision.RepositoryID, Private: revision.Private, PrivateHead: revision.PrivateHead(),
	}
}

func prReceiptKey(sessionID, requestID string) string {
	return "pr-receipt:" + sessionID + ":" + requestID
}

func (s *Service) prRequestOwner(tx *bolt.Tx, session Session) (Session, error) {
	owner, err := get[Session](tx, sessions, session.ID)
	if err != nil {
		return Session{}, err
	}
	if owner.Credential == "" || owner.Credential != session.Credential || !s.sessionAuthorized(owner) {
		return Session{}, ErrForbidden
	}
	return owner, nil
}

func (s *Service) replayPRReceipt(tx *bolt.Tx, sessionID string, ref prsource.Ref, requestID string) (*PRSubmission, error) {
	receipt, err := get[prReceipt](tx, requests, prReceiptKey(sessionID, requestID))
	if errors.Is(err, errMissing) {
		// Legacy bindings cannot replay the original response.
		_, err := get[string](tx, requests, "pr:"+sessionID+":"+requestID)
		switch {
		case errors.Is(err, errMissing):
			return nil, nil
		case err != nil:
			return nil, err
		default:
			return nil, errPRRequestUsed
		}
	}
	if err != nil {
		return nil, err
	}
	if receipt.Ref != ref {
		return nil, errPRRequestUsed
	}
	if !s.prReviewAllowed(Review{PullRequest: &receipt.Source}) {
		return nil, ErrForbidden
	}
	for _, group := range [][]PRFileReview{receipt.Response.Files, receipt.Response.Carried} {
		for _, file := range group {
			item, err := get[storedReview](tx, reviews, file.ID)
			if err != nil {
				return nil, err
			}
			if !s.prReviewAllowed(item.Review) {
				return nil, ErrForbidden
			}
		}
	}
	return &receipt.Response, nil
}
