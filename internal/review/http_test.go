package review

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func TestNavigationErrorResponses(t *testing.T) {
	for _, tc := range []struct {
		action string
		err    error
		code   int
		text   string
	}{
		{"implementation", context.DeadlineExceeded, http.StatusGatewayTimeout, "configured time limit"},
		{"implementation", reviewtools.ErrNavigationRejected, http.StatusUnprocessableEntity, "type or method"},
		{"typeDefinition", reviewtools.ErrNavigationRejected, http.StatusUnprocessableEntity, "named type"},
		{"definition", reviewtools.ErrNavigationLocation, http.StatusUnprocessableEntity, "outside this review snapshot"},
		{"definition", ErrConflict, http.StatusConflict, ErrConflict.Error()},
	} {
		response := httptest.NewRecorder()
		replyNavigation(response, tc.action, nil, tc.err)
		if response.Code != tc.code || !strings.Contains(response.Body.String(), tc.text) {
			t.Errorf("%s: got %d %s", tc.action, response.Code, response.Body)
		}
	}
}

func TestBrowserAdvertisesNavigationOnlyForSupportedReviews(t *testing.T) {
	proposal := testProposal()
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		DefaultMode:   NonBlocking,
		LoadLocalChange: func(context.Context, Session, string) (LocalChangeSet, error) {
			return LocalChangeSet{Base: "main", MergeBase: "base", Files: proposal.Files}, nil
		},
		HasLanguageServer: func(Session, Review, string) bool { return true },
		NavigationLimited: func(Review) bool { return true },
		Navigate: func(context.Context, Session, Review, Navigation) (any, error) {
			return map[string]bool{"available": true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	edit, err := s.Submit(t.Context(), owner, proposal)
	if err != nil {
		t.Fatal(err)
	}
	local, err := s.SubmitLocalChange(t.Context(), owner, LocalChangeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	const origin = "http://127.0.0.1:41871"
	for _, tc := range []struct {
		name, id, revision string
		paths              []string
		navigateStatus     int
	}{
		{"edit", edit.ID, edit.Revision, []string{"one.go", "two.go"}, http.StatusOK},
		{"local-change", local.ID, local.Revision, nil, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := origin + "/api/reviews/" + tc.id
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, url, nil))
			var view struct {
				Review
				NavigationPaths   []string `json:"navigationPaths"`
				NavigationLimited bool     `json:"navigationLimited"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &view); response.Code != http.StatusOK || err != nil {
				t.Fatalf("review detail: HTTP %d, %v", response.Code, err)
			}
			if len(view.Files) != len(proposal.Files) || !slices.Equal(view.NavigationPaths, tc.paths) ||
				view.NavigationLimited != (len(tc.paths) > 0) {
				t.Fatalf("review detail: %d files, navigation paths %v, limited %t", len(view.Files), view.NavigationPaths, view.NavigationLimited)
			}

			body, err := json.Marshal(Navigation{Revision: tc.revision, Path: "one.go", Side: "new", Line: 1, Action: "codeAction"})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, url+"/navigate", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
			response = httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != tc.navigateStatus {
				t.Fatalf("navigate: HTTP %d, want %d", response.Code, tc.navigateStatus)
			}
		})
	}
}

func TestBrowserAndAgentTrustBoundaries(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	session := newTestAgent(t, s, "a")
	origin, _ := url.Parse("https://review.example.test")
	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{ProxyOrigin: origin})
	modePath := "/api/sessions/" + session.ID + "/mode"
	for _, tc := range []struct {
		method, path, host, identity, origin string
		status                               int
	}{
		{"GET", "/", origin.Host, "", "", 401},
		{"GET", "/api/inbox", origin.Host, "", "", 401},
		{"GET", "/api/events", origin.Host, "", "", 401},
		{"GET", "/api/inbox", "wrong.example.test", "reviewer", "", 401},
		{"GET", "/api/inbox", origin.Host, "reviewer", "", 200},
		{"POST", modePath, origin.Host, "reviewer", "", 403},
		{"POST", modePath, origin.Host, "reviewer", "https://wrong.example.test", 403},
		{"POST", modePath, origin.Host, "reviewer", origin.String(), 200},
		{"POST", "/agent/v1/feedback/claim", origin.Host, "reviewer", origin.String(), 404},
	} {
		req := httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, strings.NewReader(`{"mode":"non-blocking"}`))
		req.Header.Set("X-ReviewHatch-User", tc.identity)
		req.Header.Set("Origin", tc.origin)
		resp := httptest.NewRecorder()
		browser.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, resp.Code, tc.status)
		}
	}
	local := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	resp := httptest.NewRecorder()
	local.ServeHTTP(resp, httptest.NewRequest("GET", "http://review.example.test/api/inbox", nil))
	if resp.Code != http.StatusForbidden {
		t.Fatalf("loopback accepted external host: %d", resp.Code)
	}
	lan := s.Browser(http.NotFoundHandler(), BrowserAccess{ListenAddress: netip.MustParseAddr("192.168.1.20")})
	const lanOrigin = "http://192.168.1.20:41871"
	for _, tc := range []struct {
		method, url, origin string
		status              int
	}{
		{http.MethodGet, lanOrigin + "/api/inbox", "", http.StatusOK},
		{http.MethodGet, "http://review.example.test/api/inbox", "", http.StatusForbidden},
		{http.MethodPost, lanOrigin + modePath, "http://review.example.test", http.StatusForbidden},
		{http.MethodPost, lanOrigin + modePath, lanOrigin, http.StatusOK},
		{http.MethodPost, lanOrigin + "/agent/v1/feedback/claim", lanOrigin, http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(`{"mode":"non-blocking"}`))
		req.Header.Set("Origin", tc.origin)
		resp := httptest.NewRecorder()
		lan.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("LAN %s %s: status %d, want %d", tc.method, tc.url, resp.Code, tc.status)
		}
	}
	agent := s.AgentAPI()
	req := httptest.NewRequest("POST", "http://localhost/agent/v1/feedback/claim", strings.NewReader("{}"))
	req.Header.Set("Origin", origin.String())
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
	resp = httptest.NewRecorder()
	agent.ServeHTTP(resp, req)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("agent endpoint accepted browser request: %d", resp.Code)
	}
}

func TestWildcardBrowserUsesConnectionAddress(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	session := newTestAgent(t, s, "a")
	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{ListenAddress: netip.IPv4Unspecified()})
	modePath := "/api/sessions/" + session.ID + "/mode"
	for _, tc := range []struct {
		method, local, host, path, origin string
		status                            int
	}{
		{http.MethodGet, "192.168.1.20", "192.168.1.20", "/api/inbox", "", http.StatusOK},
		{http.MethodGet, "192.168.1.21", "192.168.1.21", "/api/inbox", "", http.StatusOK},
		{http.MethodGet, "192.168.1.21", "192.168.1.20", "/api/inbox", "", http.StatusForbidden},
		{http.MethodGet, "192.168.1.21", "example.test", "/api/inbox", "", http.StatusForbidden},
		{http.MethodGet, "192.168.1.21", "localhost", "/api/inbox", "", http.StatusForbidden},
		{http.MethodGet, "", "192.168.1.21", "/api/inbox", "", http.StatusForbidden},
		{http.MethodGet, "203.0.113.1", "203.0.113.1", "/api/inbox", "", http.StatusForbidden},
		{http.MethodGet, "127.0.0.1", "localhost", "/api/inbox", "", http.StatusOK},
		{http.MethodPost, "192.168.1.21", "192.168.1.21", modePath, "http://192.168.1.21:41871", http.StatusOK},
		{http.MethodPost, "192.168.1.21", "192.168.1.21", modePath, "http://192.168.1.20:41871", http.StatusForbidden},
	} {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+":41871"+tc.path, strings.NewReader(`{"mode":"non-blocking"}`))
		req.Header.Set("Origin", tc.origin)
		if tc.local != "" {
			local := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(tc.local + ":41871"))
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, local))
		}
		resp := httptest.NewRecorder()
		browser.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("wildcard %s host %s via %q with origin %q: status %d, want %d", tc.method, tc.host, tc.local, tc.origin, resp.Code, tc.status)
		}
	}
}

func TestAuthenticatedBrowserReceivesLiveEvents(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	origin, _ := url.Parse("https://review.example.test")
	httpServer := httptest.NewTLSServer(s.Browser(http.NotFoundHandler(), BrowserAccess{ProxyOrigin: origin}))
	defer httpServer.Close()
	req, err := http.NewRequestWithContext(t.Context(), "GET", httpServer.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = origin.Host
	req.Header.Set("X-ReviewHatch-User", "reviewer")
	resp, err := httpServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)
	for _, line := range []string{"event: changed\n", "data: {}\n", "\n"} {
		if got, err := reader.ReadString('\n'); err != nil || got != line {
			t.Fatalf("initial stream: %q %v", got, err)
		}
	}
	newTestAgent(t, s, "a")
	if got, err := reader.ReadString('\n'); err != nil || got != "event: changed\n" {
		t.Fatalf("live stream: %q %v", got, err)
	}
}

func TestAgentSessionModeRequiresOwnCredential(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	newTestAgent(t, s, "a")
	other := newTestAgent(t, s, "b")
	token := strings.Repeat("a", 32)
	api := s.AgentAPI()
	for _, tc := range []struct {
		token, body string
		status      int
	}{
		{"", `{"mode":"non-blocking"}`, http.StatusForbidden},
		{token, `{"mode":"off"}`, http.StatusBadRequest},
		{token, `{"mode":"non-blocking","sessionId":"` + other.ID + `"}`, http.StatusBadRequest},
		{token, `{"mode":"non-blocking"}`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/session/mode", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Fatalf("set mode with %s: got %d, want %d", tc.body, response.Code, tc.status)
		}
	}
	for credential, mode := range map[string]string{token: NonBlocking, strings.Repeat("b", 32): Blocking} {
		session, err := s.Agent(credential)
		if err != nil || session.Mode != mode {
			t.Errorf("session mode %q, want %q: %v", session.Mode, mode, err)
		}
	}
}
