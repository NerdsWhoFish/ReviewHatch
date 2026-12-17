package review

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentRegistrationReturnsRetryAfterDuringShutdown(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("s", 32)
	request := func(ctx context.Context) *http.Request {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/agent/v1/sessions", strings.NewReader(
			`{"agent":"custom","name":"Agent","root":"/","nativeId":"native"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		return req
	}
	assertUnavailable := func(ctx context.Context) {
		t.Helper()
		response := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(response, request(ctx))
		if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "2" {
			t.Fatalf("registration during shutdown: %d %v %s", response.Code, response.Header(), response.Body)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assertUnavailable(ctx)
	if _, err := s.Agent(token); err == nil {
		t.Fatal("canceled request registered a session")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertUnavailable(t.Context())
}

func TestBrowserFetchMetadataCSPAndBodyLimit(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	session := newTestAgent(t, s, "a")
	local := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	origin, _ := url.Parse("https://review.example.test")
	proxy := s.Browser(http.NotFoundHandler(), BrowserAccess{ProxyOrigin: origin})
	modePath := "/api/sessions/" + session.ID + "/mode"
	for _, tc := range []struct {
		name, site, method, path, body string
		proxied                        bool
		status                         int
	}{
		{"same origin", "same-origin", "GET", "/api/inbox", "", false, 200},
		{"typed URL", "none", "GET", "/api/inbox", "", false, 200},
		{"no metadata", "", "GET", "/api/inbox", "", false, 200},
		{"cross site", "cross-site", "GET", "/api/reviews/missing", "", false, 403},
		{"same site", "same-site", "GET", "/api/reviews/missing/source", "", false, 403},
		{"cross site page", "cross-site", "GET", "/", "", false, 404},
		{"proxy same origin", "same-origin", "GET", "/api/inbox", "", true, 200},
		{"proxy cross site", "cross-site", "GET", "/api/inbox", "", true, 403},
		{"oversized body", "same-origin", "POST", modePath, `{"mode":"` + strings.Repeat("x", browserBodyLimit) + `"}`, false, 400},
	} {
		host, handler, requestOrigin := "http://127.0.0.1:41871", local, "http://127.0.0.1:41871"
		if tc.proxied {
			host, handler, requestOrigin = origin.String(), proxy, origin.String()
		}
		req := httptest.NewRequest(tc.method, host+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Sec-Fetch-Site", tc.site)
		req.Header.Set("Origin", requestOrigin)
		req.Header.Set("X-ReviewHatch-User", "reviewer")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.name, resp.Code, tc.status)
		}
		policy := resp.Header().Get("Content-Security-Policy")
		for _, directive := range []string{
			"default-src 'self'", "script-src 'self'", "connect-src 'self'", "img-src 'self' data:",
			"style-src 'self' 'unsafe-inline'", "worker-src 'self'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'",
		} {
			if !strings.Contains(policy, directive) {
				t.Errorf("%s: policy %q lacks %q", tc.name, policy, directive)
			}
		}
	}
}

func TestBrowserEventStreamsAreCapped(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for range maxBrowserStreams {
		if disconnect := s.connectBrowser(); disconnect == nil {
			t.Fatal("stream refused below the cap")
		} else {
			t.Cleanup(disconnect)
		}
	}
	resp := httptest.NewRecorder()
	s.Browser(http.NotFoundHandler(), BrowserAccess{}).ServeHTTP(resp, httptest.NewRequest("GET", "http://127.0.0.1:41871/api/events", nil))
	if resp.Code != http.StatusServiceUnavailable || resp.Header().Get("Retry-After") == "" {
		t.Fatalf("stream over the cap: %d %v", resp.Code, resp.Header())
	}
}
