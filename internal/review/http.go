package review

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

const (
	// The browser only sends decisions, answers, and settings; agents send
	// whole file bodies and keep the larger agentBodyLimit.
	browserBodyLimit = 4 << 20
	agentBodyLimit   = 24 << 20
	bodyReadTimeout  = 30 * time.Second

	contentSecurityPolicy = "default-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:; " +
		"style-src 'self' 'unsafe-inline'; worker-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'"
)

type BrowserAccess struct {
	ListenAddress netip.Addr
	ProxyOrigin   *url.URL
}

func (s *Service) Browser(fallback http.Handler, access BrowserAccess) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/inbox", func(w http.ResponseWriter, _ *http.Request) {
		inbox, err := s.Inbox()
		reply(w, inbox, err)
	})
	mux.HandleFunc("GET /api/reviews/{id}", s.reviewRequest)
	mux.HandleFunc("POST /api/reviews/{id}/draft-note", s.humanDraftNoteRequest)
	mux.HandleFunc("POST /api/reviews/{id}/answer", s.answerQuestionRequest)
	mux.HandleFunc("POST /api/reviews/{id}/dismiss", s.dismissQuestionRequest)
	mux.HandleFunc("POST /api/reviews/{id}/dismiss-pr", s.dismissPRRequest)
	mux.HandleFunc("POST /api/reviews/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
		var decision Decision
		if !decode(w, r, &decision) {
			return
		}
		item, err := s.Decide(r.Context(), r.PathValue("id"), decision)
		reply(w, item, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/mode", func(w http.ResponseWriter, r *http.Request) {
		var input SessionModeUpdate
		if decode(w, r, &input) {
			reply(w, input, s.SetMode(r.Context(), r.PathValue("id"), input.Mode))
		}
	})
	mux.HandleFunc("POST /api/sessions/{id}/agent-reviewers", func(w http.ResponseWriter, r *http.Request) {
		var input reviewerSelection
		if decode(w, r, &input) {
			reply(w, input, s.setReviewerSelection(r.Context(), r.PathValue("id"), input))
		}
	})
	mux.HandleFunc("POST /api/reviews/{id}/agent-reviewers/skip", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID string `json:"id"`
		}
		if decode(w, r, &input) {
			reply(w, nil, s.skipAgentReview(r.Context(), r.PathValue("id"), input.ID))
		}
	})
	mux.HandleFunc("POST /api/reviews/{id}/navigate", func(w http.ResponseWriter, r *http.Request) {
		var input Navigation
		if !decode(w, r, &input) {
			return
		}
		result, err := s.Navigation(r.Context(), r.PathValue("id"), input)
		replyNavigation(w, input.Action, result, err)
	})
	mux.HandleFunc("POST /api/sessions/{id}/close", s.closeSessionRequest)
	mux.HandleFunc("GET /api/reviews/{id}/source", s.sourceRequest)
	mux.HandleFunc("GET /api/events", s.stream)
	mux.Handle("/", fallback)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		origin := "http://" + r.Host
		if remote := access.ProxyOrigin; remote != nil {
			if r.Host != remote.Host || strings.TrimSpace(r.Header.Get("X-ReviewHatch-User")) == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			origin = remote.String()
		} else if !directBrowserHost(r, access.ListenAddress) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != origin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		// Some GETs start language-server or analysis work. Fetch metadata stops
		// another site from triggering them with an <img> or link prefetch.
		if strings.HasPrefix(r.URL.Path, "/api/") && !sameOriginFetch(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			r.Body = http.MaxBytesReader(w, r.Body, browserBodyLimit)
		}
		mux.ServeHTTP(w, r)
	})
}

// sameOriginFetch accepts requests without fetch metadata so older browsers
// and command-line clients keep working; the review ID is the remaining guard.
func sameOriginFetch(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

type reviewView struct {
	Review
	NavigationPaths   []string `json:"navigationPaths,omitempty"`
	NavigationLimited bool     `json:"navigationLimited,omitempty"`
	WrapLines         *bool    `json:"wrapLines,omitempty"`
}

func (s *Service) reviewRequest(w http.ResponseWriter, r *http.Request) {
	item, err := s.Review(r.PathValue("id"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	view := reviewView{Review: item}
	if session, err := s.reviewOwner(item.SessionID); err == nil {
		s.startLocalChangeWork(r.Context(), session, item)
		if s.ops.ReviewWrapLines != nil {
			view.WrapLines = s.ops.ReviewWrapLines(session, item)
		}
		for _, file := range item.Files {
			if s.navigationAvailable(session, item, file.Path) ||
				(item.PullRequest != nil && item.PullRequest.PreviousPath != "" && s.navigationAvailable(session, item, item.PullRequest.PreviousPath)) {
				view.NavigationPaths = append(view.NavigationPaths, file.Path)
			}
		}
	}
	if s.ops.NavigationLimited != nil && item.supportsNavigation() {
		view.NavigationLimited = s.ops.NavigationLimited(item)
	}
	reply(w, view, nil)
}

func (s *Service) sourceRequest(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	path := query.Get("path")
	source, err := s.readSource(r.Context(), r.PathValue("id"), query.Get("revision"), query.Get("side"), path)
	reply(w, map[string]any{
		"path": path, "content": source.content,
		"navigationAvailable": source.navigation,
	}, err)
}

func directBrowserHost(r *http.Request, address netip.Addr) bool {
	if address == netip.IPv4Unspecified() {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok {
			return false
		}
		address = local.AddrPort().Addr().Unmap()
		if !address.Is4() || (!address.IsLoopback() && !address.IsPrivate()) {
			return false
		}
	}
	requestURL := url.URL{Host: r.Host}
	name := requestURL.Hostname()
	if !address.IsValid() {
		return name == "127.0.0.1" || name == "localhost"
	}
	if name == "localhost" {
		return address.IsLoopback()
	}
	ip, err := netip.ParseAddr(name)
	return err == nil && ip == address
}

func (s *Service) stream(w http.ResponseWriter, r *http.Request) {
	disconnect := s.connectBrowser()
	if disconnect == nil {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer disconnect()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	write := func(data string) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, data); err != nil {
			return false
		}
		return controller.Flush() == nil
	}

	changed := s.Changed()
	if !write("event: changed\ndata: {}\n\n") {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if !write("event: heartbeat\ndata: {}\n\n") {
				return
			}
		case <-changed:
			changed = s.Changed()
			if !write("event: changed\ndata: {}\n\n") {
				return
			}
		}
	}
}

func (s *Service) AgentAPI() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /agent/v1/queue/{action}", s.agentOnly(s.editQueueRequest))
	mux.HandleFunc("POST /reviewer/v1/verdict", func(w http.ResponseWriter, r *http.Request) {
		var input ReviewerVerdictInput
		if decode(w, r, &input) {
			reply(w, nil, s.submitReviewerVerdict(r.Context(), bearer(r), input))
		}
	})
	mux.HandleFunc("POST /agent/v1/questions", s.agentOnly(s.questionObserverRequest))
	mux.HandleFunc("POST /agent/v1/questions/claude", s.agentOnly(s.claudeQuestionRequest))
	mux.HandleFunc("POST /agent/v1/lint/turn", s.agentOnly(s.turnLintRequest))
	mux.HandleFunc("POST /agent/v1/tasks", s.agentOnly(s.updateTasksRequest))
	mux.HandleFunc("POST /agent/v1/notes", s.agentOnly(s.queueNoteRequest))
	mux.HandleFunc("POST /agent/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		var input Registration
		if decode(w, r, &input) {
			value, err := s.register(r.Context(), bearer(r), input)
			reply(w, value, err)
		}
	})
	mux.HandleFunc("POST /agent/v1/session/name", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input SessionNameUpdate
		if decode(w, r, &input) {
			value, err := s.SetSessionName(r.Context(), session, input)
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/session/description", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input SessionDescriptionUpdate
		if decode(w, r, &input) {
			value, err := s.SetSessionDescription(r.Context(), session, input)
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/session/mode", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input SessionModeUpdate
		if decode(w, r, &input) {
			reply(w, input, s.SetMode(r.Context(), session.ID, input.Mode))
		}
	}))
	mux.HandleFunc("POST /agent/v1/session/start", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct{}
		if decode(w, r, &input) {
			reply(w, nil, s.StartSession(r.Context(), session.ID))
		}
	}))
	mux.HandleFunc("POST /agent/v1/session/end", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct{}
		if decode(w, r, &input) {
			reply(w, nil, s.CloseSession(r.Context(), session.ID))
		}
	}))
	mux.HandleFunc("POST /agent/v1/local-changes", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input LocalChangeRequest
		if decode(w, r, &input) {
			value, err := s.SubmitLocalChange(r.Context(), session, input)
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/local-changes/{id}/status", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct{}
		if decode(w, r, &input) {
			value, err := s.LocalChangeStatus(r.Context(), session, r.PathValue("id"))
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/reviews", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input Proposal
		if decode(w, r, &input) {
			if input.Kind == GitHubPR {
				value, err := s.SubmitPR(r.Context(), session, input)
				reply(w, value, err)
				return
			}
			value, err := s.Submit(r.Context(), session, input)
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/reviews/{id}/applied", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct {
			Revision string `json:"revision"`
			Applied  bool   `json:"applied"`
			Application
		}
		if decode(w, r, &input) {
			reply(w, nil, s.reportApplication(r.Context(), session, r.PathValue("id"), input.Revision, input.Applied, input.Application))
		}
	}))
	mux.HandleFunc("POST /agent/v1/reviews/{id}/annotations", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct {
			Revision string    `json:"revision"`
			Comments []Comment `json:"comments"`
		}
		if decode(w, r, &input) {
			reply(w, nil, s.Annotate(session, r.PathValue("id"), input.Revision, input.Comments))
		}
	}))
	mux.HandleFunc("POST /agent/v1/feedback/claim", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct {
			ID          string `json:"id"`
			WaitSeconds int    `json:"waitSeconds"`
		}
		if decode(w, r, &input) {
			if input.WaitSeconds < 0 || input.WaitSeconds > 30 || (input.WaitSeconds > 0 && input.ID != "") {
				reply(w, nil, ErrInvalid)
				return
			}
			if input.WaitSeconds > 0 {
				value, err := s.WaitFeedback(r.Context(), session, time.Duration(input.WaitSeconds)*time.Second)
				reply(w, value, err)
				return
			}
			value, err := s.ClaimFeedback(r.Context(), session, input.ID)
			reply(w, value, err)
		}
	}))
	mux.HandleFunc("POST /agent/v1/feedback/{id}/ack", s.agentOnly(func(w http.ResponseWriter, r *http.Request, session Session) {
		var input struct {
			State string `json:"state"`
		}
		if decode(w, r, &input) {
			reply(w, nil, s.AckFeedback(session, r.PathValue("id"), input.State))
		}
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := r.Context().Err(); err != nil {
			reply(w, nil, err)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Service) agentOnly(handle func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, err := s.Agent(bearer(r))
		if err != nil {
			reply(w, nil, err)
			return
		}
		handle(w, r, session)
	}
}

func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

// decode bounds how long a body may trickle in. The deadline is cleared
// afterwards because net/http keeps reading the connection to detect a
// disconnect, and a stale deadline would cancel long-polling handlers.
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	defer func() { _ = controller.SetReadDeadline(time.Time{}) }()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, agentBodyLimit))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		reply(w, nil, ErrInvalid)
		return false
	}
	return true
}

func replyNavigation(w http.ResponseWriter, action string, result any, err error) {
	status := http.StatusUnprocessableEntity
	var message string
	switch {
	case errors.Is(err, reviewtools.ErrNavigationBusy):
		w.Header().Set("Retry-After", "2")
		status, message = http.StatusServiceUnavailable, "Language servers are busy with other reviews. Retry in a moment."
	case errors.Is(err, context.DeadlineExceeded):
		status, message = http.StatusGatewayTimeout, "The language server reached its configured time limit. Retry or increase the profile timeout."
	case errors.Is(err, context.Canceled):
		status, message = http.StatusRequestTimeout, "Navigation was cancelled."
	case errors.Is(err, reviewtools.ErrNavigationLocation):
		message = "The target is outside this review snapshot."
	case errors.Is(err, reviewtools.ErrNavigationContext):
		message = "Some source was unavailable for the navigation snapshot. This may affect the result."
	case errors.Is(err, reviewtools.ErrNavigationUnsupported):
		message = "The language server does not provide this action for this file."
	case errors.Is(err, reviewtools.ErrNavigationRejected):
		switch action {
		case "implementation":
			message = "The server could not find implementations for this selection. Select a type or method."
		case "typeDefinition":
			message = "The server could not resolve a type definition for this selection. Select a value or named type."
		default:
			message = "The language server could not answer for this selection. Try another symbol."
		}
	default:
		reply(w, result, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

var (
	errAnswerAwaitingConfirmation = errors.New("the answer was sent and Codex has not confirmed it yet")
	errRequestChangesNeedsNote    = errors.New("request changes needs a reviewer comment or general note")
)

const retryAfterSeconds = "2"

// unavailable reports errors a client should retry: the request was cut off
// by graceful shutdown, or storage is closed or briefly locked.
func unavailable(err error) bool {
	switch failureKind(err) {
	case "canceled", "timeout", "unavailable":
		return true
	}
	return false
}

func reply(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if errors.Is(err, errAnswerAwaitingConfirmation) {
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(value)
		return
	}
	if err != nil {
		status, message := http.StatusInternalServerError, "ReviewRabbit could not complete the request."
		inputError, localInput := errors.AsType[LocalChangeInputError](err)
		queueError, queueConflict := errors.AsType[editQueueError](err)
		switch {
		case unavailable(err):
			status, message = http.StatusServiceUnavailable, "ReviewRabbit is temporarily unavailable, for example while restarting. Retry the request."
			w.Header().Set("Retry-After", retryAfterSeconds)
		case errors.Is(err, errRequestChangesNeedsNote):
			status, message = http.StatusBadRequest, "Request changes needs a comment or a general note so the agent knows what to change."
		case errors.Is(err, ErrInvalid):
			status, message = http.StatusBadRequest, ErrInvalid.Error()
		case errors.Is(err, ErrForbidden):
			status, message = http.StatusForbidden, ErrForbidden.Error()
		case errors.Is(err, ErrNotFound):
			status, message = http.StatusNotFound, ErrNotFound.Error()
		case queueConflict:
			status, message = http.StatusConflict, queueError.Error()
		case errors.Is(err, ErrConflict):
			status, message = http.StatusConflict, ErrConflict.Error()
		case errors.Is(err, errAgentReviewPending):
			status, message = http.StatusConflict, "Agent reviews are still running. Wait for them or skip the remaining reviewers."
		case errors.Is(err, ErrLocalChangeMoved):
			status, message = http.StatusConflict, err.Error()
		case localInput:
			status, message = http.StatusUnprocessableEntity, inputError.Error()
		case errors.Is(err, errPRChanged), errors.Is(err, errPRRequestUsed), errors.Is(err, errPRStaleFeedback):
			status, message = http.StatusConflict, err.Error()
		case errors.Is(err, prsource.ErrRateLimited):
			status, message = http.StatusTooManyRequests, prsource.ErrRateLimited.Error()
		case errors.Is(err, prsource.ErrTimedOut):
			status, message = http.StatusGatewayTimeout, prsource.ErrTimedOut.Error()
		case errors.Is(err, errPRLoad):
			status, message = http.StatusBadGateway, "GitHub pull request could not be loaded. Check repository access and try again."
		case errors.Is(err, errNoteQueueFull):
			status, message = http.StatusTooManyRequests, errNoteQueueFull.Error()
		}
		w.WriteHeader(status)
		body := map[string]string{"error": message}
		if queueConflict {
			body["code"] = EditQueueConflictCode
		}
		value = body
	}
	_ = json.NewEncoder(w).Encode(value)
}
