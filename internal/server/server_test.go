package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHealth(t *testing.T) {
	recorder := httptest.NewRecorder()
	Handler(nil).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/health", nil))

	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("health response: status=%d headers=%v", recorder.Code, recorder.Header())
	}
	if recorder.Body.String() != "{\"status\":\"ok\"}\n" {
		t.Fatalf("health body = %q", recorder.Body.String())
	}
}

func TestUnknownAPIRoute(t *testing.T) {
	handler := Handler(fstest.MapFS{"index.html": {Data: []byte("<title>ReviewRabbit</title>")}})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/missing", nil))

	if recorder.Code != http.StatusNotFound || strings.Contains(recorder.Body.String(), "ReviewRabbit") {
		t.Fatalf("unknown API response: status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestListenPortInUse(t *testing.T) {
	listener, err := Listen("127.0.0.1", "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("listener = %q, split error = %v", listener.Addr(), err)
	}
	other, err := Listen(host, port)
	if err == nil {
		_ = other.Close()
		t.Fatal("second listener bound to an occupied port")
	}
	if !strings.Contains(err.Error(), "listen on "+listener.Addr().String()) {
		t.Fatalf("startup error did not identify the listener: %v", err)
	}
}
