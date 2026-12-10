package review

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

var (
	ErrInvalid   = errors.New("invalid review request")
	ErrConflict  = errors.New("review or session state changed")
	ErrForbidden = errors.New("session credentials are not authorized")
	ErrNotFound  = errMissing
)

type Operations struct {
	DefaultMode   string
	AuthorizeRoot func(string) (string, error)
	Check         func(context.Context, Session, Review) ([]Finding, error)
	Baseline      func(Session, Review) error
	Render        func(Session, Review, Delivery) (string, error)
	Navigate      func(context.Context, Session, Review, Navigation) (any, error)
	ReadSource    func(context.Context, Session, Review, string, string) (string, error)
	Logger        *slog.Logger
	Tracer        trace.Tracer
}

type Navigation struct {
	Revision string `json:"revision"`
	Path     string `json:"path"`
	Side     string `json:"side"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Action   string `json:"action"`
	NewName  string `json:"newName,omitempty"`
}

type storedReview struct {
	Review
	HandedOff bool `json:"handedOff,omitempty"`
}

type Service struct {
	db      *bolt.DB
	ops     Operations
	mu      sync.Mutex
	waiters map[string]bool
	events  chan struct{}
}

func OpenService(directory string, ops Operations) (*Service, error) {
	db, err := openStore(directory)
	if err != nil {
		return nil, err
	}
	if ops.Logger == nil {
		ops.Logger = slog.New(slog.DiscardHandler)
	}
	if ops.Tracer == nil {
		ops.Tracer = noop.NewTracerProvider().Tracer("reviewhatch/review")
	}
	if ops.DefaultMode == "" {
		ops.DefaultMode = Blocking
	}
	s := &Service{db: db, ops: ops, waiters: map[string]bool{}, events: make(chan struct{})}
	if err := s.recover(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error {
	return s.db.Close()
}

func (s *Service) recover() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		var interrupted []storedReview
		if err := each(tx, reviews, func(item storedReview) error {
			if item.Status == Linting || item.Status == Pending || (item.Status == Released && !item.HandedOff) {
				interrupted = append(interrupted, item)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, item := range interrupted {
			item.Status, item.Reason = Cancelled, "The agent request ended when the server restarted."
			if err := saveReview(tx, item); err != nil {
				return err
			}
		}
		var interruptedDeliveries []Delivery
		if err := each(tx, deliveries, func(item Delivery) error {
			if item.State == deliveryWaking || item.State == deliveryClaimed {
				interruptedDeliveries = append(interruptedDeliveries, item)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, item := range interruptedDeliveries {
			item.State = deliveryUncertain
			if err := saveDelivery(tx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

func tokenDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func validLabel(value string, max int) bool {
	return value != "" && len(value) <= max && !strings.ContainsAny(value, "\x00\r\n")
}

func (s *Service) Register(token string, data Registration) (Session, error) {
	if len(token) < 32 || len(token) > 128 || !validLabel(data.Agent, 48) || !validLabel(data.Name, 160) ||
		!validLabel(data.NativeID, 180) || len(data.Capabilities) > 32 || s.ops.AuthorizeRoot == nil {
		return Session{}, ErrInvalid
	}
	for _, capability := range data.Capabilities {
		if !validLabel(capability, 80) {
			return Session{}, ErrInvalid
		}
	}
	root, err := s.ops.AuthorizeRoot(data.Root)
	if err != nil {
		return Session{}, ErrForbidden
	}
	digest := tokenDigest(token)
	key := tokenDigest(data.Agent + "\x00" + data.NativeID + "\x00" + root)
	var session Session
	isNew := false
	err = s.db.Update(func(tx *bolt.Tx) error {
		id, found := get[string](tx, sessionKeys, key)
		if found == nil {
			session, err = get[Session](tx, sessions, id)
			if err != nil {
				return err
			}
			if session.Credential != digest {
				return ErrForbidden
			}
			return nil
		}
		if !errors.Is(found, errMissing) {
			return found
		}
		if _, err := get[string](tx, credentials, digest); !errors.Is(err, errMissing) {
			return ErrConflict
		}
		session = Session{ID: rand.Text(), Agent: data.Agent, Name: data.Name, Mode: s.ops.DefaultMode,
			Root: root, NativeID: data.NativeID, Credential: digest, Capabilities: data.Capabilities}
		if err := put(tx, sessions, session.ID, session); err != nil {
			return err
		}
		if err := put(tx, sessionKeys, key, session.ID); err != nil {
			return err
		}
		isNew = true
		return put(tx, credentials, digest, session.ID)
	})
	if err == nil && isNew {
		s.changed()
	}
	return session.public(), err
}

func (s *Service) Agent(token string) (Session, error) {
	var session Session
	err := s.db.View(func(tx *bolt.Tx) error {
		id, err := get[string](tx, credentials, tokenDigest(token))
		if errors.Is(err, errMissing) {
			return ErrForbidden
		}
		if err != nil {
			return err
		}
		session, err = get[Session](tx, sessions, id)
		return err
	})
	return session, err
}

func (s *Service) SetMode(sessionID, mode string) error {
	if mode != Blocking && mode != NonBlocking {
		return ErrInvalid
	}
	err := s.db.Update(func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil {
			return err
		}
		session.Mode = mode
		return put(tx, sessions, sessionID, session)
	})
	if err == nil {
		s.changed()
	}
	return err
}

func (s *Service) Inbox() (Inbox, error) {
	view := Inbox{Sessions: []Session{}, Reviews: []Summary{}}
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := each(tx, sessions, func(session Session) error {
			view.Sessions = append(view.Sessions, session.public())
			return nil
		}); err != nil {
			return err
		}
		return each(tx, reviews, func(item storedReview) error {
			view.Reviews = append(view.Reviews, item.Summary)
			return nil
		})
	})
	slices.SortFunc(view.Reviews, func(a, b Summary) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return view, err
}

func (s *Service) Review(id string) (Review, error) {
	var item storedReview
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		item, err = get[storedReview](tx, reviews, id)
		return err
	})
	return item.Review, err
}

func (s *Service) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.events
}

func (s *Service) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.events)
	s.events = make(chan struct{})
}

func saveReview(tx *bolt.Tx, item storedReview) error {
	item.UpdatedAt = time.Now().UTC()
	return put(tx, reviews, item.ID, item)
}

func validatePath(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\\x00\r\n") &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

func proposalDigest(value Proposal) string {
	data, _ := json.Marshal(value)
	return tokenDigest(string(data))
}
