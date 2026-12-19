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

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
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
	DefaultMode         string
	ProjectDefaultMode  func(string) string
	PRProgressDir       string
	LoadPR              func(context.Context, string) (prsource.Revision, error)
	LoadLocalChange     func(context.Context, Session, string) (LocalChangeSet, error)
	AnalyzeLocalChange  func(context.Context, Session, Review, func(AdvisoryToolsResult))
	LoadPRDiscussion    func(context.Context, prsource.Revision) ([]prsource.Note, error)
	AnalyzePR           func(context.Context, prsource.Revision, func(string, AdvisoryToolsResult))
	AuthorizePrivatePR  func(string, string) bool
	RecentActivityLimit *int
	// HistoryRetentionDays bounds finished review history. Nil uses the
	// default; zero keeps history forever.
	HistoryRetentionDays *int
	ReviewSound          *bool
	WrapLines            *bool
	ReviewWrapLines      func(Session, Review) *bool
	Theme                ThemeSettings
	OpenInbox            func(context.Context) error
	AuthorizeRoot        func(string) (string, error)
	AuthorizeScopedEdit  func(Session, string, []File) bool
	ReviewPathsAllowed   func(Session, string, []File) bool
	LookupCodexTitle     func(context.Context, Session) (string, error)
	WatchQuestion        func(context.Context, Session, NativeQuestionCall, PublishQuestion) (QuestionResolution, error)
	AuthenticateNative   func(Session) bool
	Check                func(context.Context, Session, Review) ([]Finding, error)
	CheckLSP             func(context.Context, Session, Review) ([]Finding, error)
	CaptureDeferredEdit  func(context.Context, Session, Review) error
	CheckTurn            func(context.Context, Session, map[string][]string) ([]Finding, error)
	Baseline             func(Session, Review) error
	ApplyHeldEdit        func(context.Context, Session, Review) (Application, error)
	Render               func(Session, Review, Delivery) (string, error)
	HasLanguageServer    func(Session, Review, string) bool
	NavigationLimited    func(Review) bool
	Navigate             func(context.Context, Session, Review, Navigation) (any, error)
	ReadSource           func(context.Context, Session, Review, string, string) (string, error)
	ReviewerProfiles     func(root string) []ReviewerProfile
	RunReviewerTurn      func(context.Context, ReviewerTurn) error
	CloseReviewer        func(sessionID, profile string)
	Logger               *slog.Logger
	Tracer               trace.Tracer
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
	HandedOff     bool                `json:"handedOff,omitempty"`
	HandedOffAt   time.Time           `json:"handedOffAt,omitzero"`
	LintDeferred  bool                `json:"lintDeferred,omitempty"`
	ReviewerBatch *reviewerBatch      `json:"reviewerBatch,omitempty"`
	ApplyMembers  []nativeApplyMember `json:"applyMembers,omitempty"`
	QueueOwned    bool                `json:"queueOwned,omitempty"`
}

type Service struct {
	db              *bolt.DB
	ops             Operations
	mu              sync.Mutex
	waiters         map[string]context.Context
	events          chan struct{}
	browserStreams  int
	lastBrowserOpen time.Time
	recentLimit     int
	titleQueue      chan Session
	titlePending    map[string]bool
	questions       *liveQuestions
	tasks           taskSnapshots
	prCheckpointMu  sync.Mutex
	prImportMu      [64]sync.Mutex
	reviewWorkMu    sync.Mutex
	reviewWorkers   sync.WaitGroup
	reviewContext   context.Context
	reviewCancel    context.CancelFunc
	prAnalyzing     map[string]bool
	changeAnalyzing map[string]bool
	reviewerWork    *reviewerWork

	nativeBatchMu     sync.Mutex
	nativeEditBatches map[nativeEditBatchKey]*nativeEditBatch
	nativeQueuedEdits map[string]Review
	editQueueCancels  map[string]context.CancelFunc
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
	if ops.Theme.Base == "" {
		ops.Theme.Base = "dracula"
	}
	recentLimit := 10
	if ops.RecentActivityLimit != nil {
		recentLimit = max(0, *ops.RecentActivityLimit)
	}
	s := &Service{db: db, ops: ops, waiters: map[string]context.Context{}, events: make(chan struct{}), recentLimit: recentLimit}
	s.tasks.bySession = make(map[string]taskSnapshot)
	if ops.LookupCodexTitle != nil {
		s.titleQueue = make(chan Session, 32)
		s.titlePending = make(map[string]bool)
	}
	if err := s.recover(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Retention failures are logged and retried by the maintenance loop.
	_, _ = s.PruneHistory(context.Background(), time.Now())
	s.questions = newLiveQuestions()
	s.reviewContext, s.reviewCancel = context.WithCancel(context.Background())
	s.prAnalyzing = make(map[string]bool)
	s.changeAnalyzing = make(map[string]bool)
	s.editQueueCancels = make(map[string]context.CancelFunc)
	s.startReviewerWork()
	return s, nil
}

func (s *Service) Close() error {
	s.reviewWorkMu.Lock()
	s.reviewCancel()
	s.reviewWorkMu.Unlock()
	s.reviewWorkers.Wait()
	if s.reviewerWork != nil {
		s.reviewerWork.wait()
	}
	if s.questions != nil {
		s.questions.close()
	}
	return s.db.Close()
}

// eachActiveReview decodes only reviews that are linting, pending, or
// released, so startup and maintenance cost does not grow with history.
func eachActiveReview(tx *bolt.Tx, visit func(storedReview) error) error {
	var ids []string
	if err := tx.Bucket(activeReviews).ForEach(func(key, _ []byte) error {
		ids = append(ids, string(key))
		return nil
	}); err != nil {
		return err
	}
	for _, id := range ids {
		item, err := get[storedReview](tx, reviews, id)
		if errors.Is(err, errMissing) {
			continue
		}
		if err != nil {
			return err
		}
		if activeReview(item.Status) {
			if err := visit(item); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) recover() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if _, err := pruneEditQueues(tx, time.Now(), true); err != nil {
			return err
		}
		if err := recoverAgentReviews(tx); err != nil {
			return err
		}
		var interrupted []storedReview
		var detachedPRs []storedReview
		if err := eachActiveReview(tx, func(item storedReview) error {
			if item.Kind == GitHubPR {
				if item.Status == Pending && item.Detached {
					detachedPRs = append(detachedPRs, item)
				}
				return nil
			}
			// Only edits have a hook waiting on them; markdown and local-change
			// reviews stay pending across restarts without losing their reviewer.
			if item.Kind != "edit" {
				return nil
			}
			if item.Status == Linting || (item.Status == Pending && !item.Detached) || (item.Status == Released && !item.HandedOff) {
				interrupted = append(interrupted, item)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, item := range interrupted {
			if err := disconnectReview(tx, item); err != nil {
				return err
			}
		}
		for _, item := range detachedPRs {
			item.Detached = false
			if item.Reason == detachedReviewReason {
				item.Reason = ""
			}
			if err := storeReview(tx, item); err != nil {
				return err
			}
		}
		if err := recoverPRDiscussions(tx); err != nil {
			return err
		}
		var interruptedDeliveries []Delivery
		if err := eachOpenDelivery(tx, func(item Delivery) error {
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
		_, err := pruneQueuedNotes(tx, time.Now())
		return err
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
	return s.register(context.Background(), token, data)
}

func (s *Service) register(ctx context.Context, token string, data Registration) (Session, error) {
	if len(token) < 32 || len(token) > 128 || !validLabel(data.Agent, 48) || !validLabel(data.Name, 160) ||
		!validLabel(data.NativeID, 180) || len(data.Capabilities) > 32 || s.ops.AuthorizeRoot == nil {
		return Session{}, ErrInvalid
	}
	for _, capability := range data.Capabilities {
		if !validLabel(capability, 80) {
			return Session{}, ErrInvalid
		}
	}
	var title string
	if data.NativeTitle != nil && *data.NativeTitle != "" {
		var err error
		title, err = NormalizeSessionName(*data.NativeTitle)
		if err != nil {
			return Session{}, err
		}
	}
	root, err := s.ops.AuthorizeRoot(data.Root)
	if err != nil {
		return Session{}, ErrForbidden
	}
	digest := tokenDigest(token)
	mode := s.ops.DefaultMode
	if s.ops.ProjectDefaultMode != nil {
		if configured := s.ops.ProjectDefaultMode(root); configured == Blocking || configured == NonBlocking {
			mode = configured
		}
	}
	candidate := Session{Agent: data.Agent, Name: data.Name, NativeTitle: title, Mode: mode,
		Root: root, NativeID: data.NativeID, Credential: digest, Capabilities: data.Capabilities}
	if !s.sessionAuthorized(candidate) {
		return Session{}, ErrForbidden
	}
	key := tokenDigest(data.Agent + "\x00" + data.NativeID + "\x00" + root)
	var session Session
	visibleChange := false
	err = s.write(ctx, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, found := get[string](tx, sessionKeys, key)
		if found == nil {
			session, err = get[Session](tx, sessions, id)
			if err != nil {
				return err
			}
			if session.Credential == digest {
				if data.NativeTitle != nil && session.NativeTitle != title {
					before := session.displayName()
					session.NativeTitle = title
					visibleChange = before != session.displayName()
					return put(tx, sessions, id, session)
				}
				return nil
			}
			// A pre-upgrade registration could reserve a native identity without proof.
			// Give the verified hook a fresh session without transferring prior history.
			if s.sessionAuthorized(session) {
				return ErrForbidden
			}
		} else if !errors.Is(found, errMissing) {
			return found
		}
		if _, err := get[string](tx, credentials, digest); !errors.Is(err, errMissing) {
			return ErrConflict
		}
		session = candidate
		session.ID = rand.Text()
		session.CreatedAt = time.Now().UTC()
		group, err := s.threadSessions(tx, session)
		if err != nil {
			return err
		}
		if len(group) != 0 {
			session.Mode = threadMode(group)
			session.Hidden = !slices.ContainsFunc(group, func(peer Session) bool { return !peer.Hidden })
			primary := slices.MinFunc(group, compareSessionAge)
			session.ExplicitName, session.Description = primary.ExplicitName, primary.Description
		}
		// The group for a custom session can contain only the registration candidate.
		if !slices.ContainsFunc(group, func(peer Session) bool { return peer.ID != session.ID }) {
			if err := s.seedReviewerDefaults(tx, session); err != nil {
				return err
			}
		}
		if err := put(tx, sessions, session.ID, session); err != nil {
			return err
		}
		if err := put(tx, sessionKeys, key, session.ID); err != nil {
			return err
		}
		visibleChange = true
		return put(tx, credentials, digest, session.ID)
	})
	if data.NativeTitle != nil {
		_, span := s.ops.Tracer.Start(ctx, "review.session.report_title")
		recordChangeOutcome(span, visibleChange, err)
		span.End()
	}
	if err != nil {
		return Session{}, err
	}
	if visibleChange {
		s.changed()
	}
	if data.NativeTitle == nil && session.Agent == "codex" && slices.Contains(session.Capabilities, "wake") {
		s.scheduleTitleRefresh(session)
	}
	return session.public(), nil
}

func (s *Service) sessionAuthorized(session Session) bool {
	if session.Agent == "codex" || session.Agent == "claude" {
		return s.ops.AuthenticateNative != nil && s.ops.AuthenticateNative(session)
	}
	return true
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
	if err == nil && !s.sessionAuthorized(session) {
		return Session{}, ErrForbidden
	}
	return session, err
}

func (s *Service) SetMode(ctx context.Context, sessionID, mode string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.mode")
	defer span.End()
	if mode != Blocking && mode != NonBlocking {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
		return ErrInvalid
	}
	span.SetAttributes(attribute.String("reviewhatch.review.mode", mode))
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil {
			return err
		}
		group, err := s.threadSessions(tx, session)
		if err != nil {
			return err
		}
		for _, peer := range group {
			if peer.Mode == mode {
				continue
			}
			peer.Mode = mode
			if err := put(tx, sessions, peer.ID, peer); err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func (s *Service) Review(id string) (Review, error) {
	if item, ok := s.question(id); ok {
		return item, nil
	}
	queued := s.queuedNativeEdit(id)
	var item storedReview
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		item, err = s.visibleReview(tx, id)
		if errors.Is(err, errMissing) && queued.ID != "" {
			session, err := get[Session](tx, sessions, queued.SessionID)
			if err != nil {
				return err
			}
			if !s.pathsAllowed(session, queued.Scope, queued.Files) {
				return ErrForbidden
			}
			item.Review = queued
			return nil
		}
		if err == nil && item.PullRequest != nil {
			return s.showPRDetails(tx, &item.Review)
		}
		return err
	})
	item.Check = inboxSummary(item.Review).Check
	return item.Review, err
}

func (s *Service) visibleReview(tx *bolt.Tx, id string) (storedReview, error) {
	item, err := get[storedReview](tx, reviews, id)
	if err == nil && !s.prReviewAllowed(item.Review) {
		return storedReview{}, ErrForbidden
	}
	if err != nil || (item.Kind != "edit" && item.Kind != LocalChangeKind) {
		return item, err
	}
	session, err := get[Session](tx, sessions, item.SessionID)
	if err != nil {
		return storedReview{}, err
	}
	if !s.pathsAllowed(session, item.Scope, item.Files) {
		return storedReview{}, ErrForbidden
	}
	return item, nil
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
	return storeReview(tx, item)
}

// storeReview is the only way to write a review record; it keeps the
// summary and active indexes in step with the full record.
func storeReview(tx *bolt.Tx, item storedReview) error {
	if err := put(tx, reviews, item.ID, item); err != nil {
		return err
	}
	return indexReview(tx, item)
}

func validatePath(path string) bool {
	return path != "." && fs.ValidPath(path) && !strings.ContainsAny(path, "\\\x00\r\n") &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

func proposalDigest(value Proposal) string {
	value.Subagent = ""
	value.NoteKey = ""
	value.NativeTurnID = ""
	value.NativePartial = false
	value.ReserveFeedback = false
	data, _ := json.Marshal(value)
	return tokenDigest(string(data))
}
