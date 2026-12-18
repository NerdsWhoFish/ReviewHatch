package browsertelemetry

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestRelayReconstructsPayloadAndHeaders(t *testing.T) {
	type packet struct {
		headers http.Header
		body    string
	}
	deliveries := make(chan packet, 2)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		deliveries <- packet{r.Header.Clone(), string(body)}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer collector.Close()
	tracer := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tracer.Shutdown(context.Background()) })
	handler, err := New(Config{
		URL: collector.URL + "/collect/test", Origin: "https://review.test", Version: "1.0.0",
		Environment: "test", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tracer: tracer.Tracer("test"),
	})
	if err != nil {
		t.Fatal(err)
	}
	settings := httptest.NewRecorder()
	handler.ServeHTTP(settings, httptest.NewRequest(http.MethodGet, "/api/telemetry", nil))
	if settings.Code != http.StatusOK || !strings.Contains(settings.Body.String(), `"enabled":true`) ||
		strings.Contains(settings.Body.String(), collector.URL) || strings.Contains(settings.Body.String(), "review.test") {
		t.Fatalf("unexpected public settings: %d %s", settings.Code, settings.Body.String())
	}
	const payload = `{
		"meta":{"user":{"email":"private"},"page":{"url":"private"},"session":{"id":"private","attributes":{"sampled":true}}},
		"events":[{"name":"page_load","timestamp":"private"},{"name":"private"}],
		"exceptions":[{"type":"TypeError","value":"private","stacktrace":{"frames":[{"filename":"private"}]},
			"context":{"operation":"inbox.notification","extra":"private"}}],
		"measurements":[{"type":"web-vitals","values":{"lcp":35,"LCP":100,"REG":111,"FCP":58,"cls":-1}}],
		"logs":[{"message":"private"}],"traces":{"private":"private"}
	}`
	var previous string
	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "/api/telemetry", strings.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		for _, key := range []string{"Authorization", "Cookie", "Origin", "X-Faro-Session-Id", "Baggage", "Traceparent"} {
			request.Header.Set(key, "private")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("status = %d", response.Code)
		}
		packet := <-deliveries
		session := packet.headers.Get("X-Faro-Session-Id")
		decoded, err := hex.DecodeString(session)
		if err != nil || len(decoded) != 16 || previous == session {
			t.Fatalf("unexpected relay identifier %q", session)
		}
		previous = session
		if packet.headers.Get("Origin") != "https://review.test" || packet.headers.Get("Traceparent") == "" ||
			packet.headers.Get("Traceparent") == "private" || packet.headers.Get("Authorization") != "" ||
			packet.headers.Get("Baggage") != "" || packet.headers.Get("Cookie") != "" ||
			strings.Contains(packet.body, "private") {
			t.Fatalf("unexpected relay fields: %v %s", packet.headers, packet.body)
		}
		var clean envelope
		if err := json.Unmarshal([]byte(packet.body), &clean); err != nil {
			t.Fatal(err)
		}
		if clean.Meta["sdk"]["version"] == "" || clean.Meta["app"]["name"] != "reviewhatch" ||
			len(clean.Events) != 1 || clean.Events[0].Name != "page_load" ||
			len(clean.Exceptions) != 1 || clean.Exceptions[0].Value != "TypeError" ||
			clean.Exceptions[0].Context["operation"] != "inbox.notification" ||
			len(clean.Measurements) != 1 || len(clean.Measurements[0].Values) != 2 ||
			clean.Measurements[0].Values["lcp"] != 35 || clean.Measurements[0].Values["fcp"] != 58 {
			t.Fatalf("unexpected metrics and events: %s", packet.body)
		}
	}
}

func TestRelayRejectionPaths(t *testing.T) {
	var log bytes.Buffer
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/collect/test" {
			t.Error("relay followed collector redirect")
		}
		w.Header().Set("Location", "/private")
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = io.WriteString(w, "private collector details")
	}))
	defer collector.Close()
	handler, err := New(Config{
		URL: collector.URL + "/collect/test", Origin: "https://review.test",
		Logger: slog.New(slog.NewTextHandler(&log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		handler http.Handler
		body    string
		status  int
	}{
		{disabled, `invalid`, http.StatusNoContent},
		{handler, `{}`, http.StatusNoContent},
		{handler, `{} {}`, http.StatusBadRequest},
		{handler, strings.Repeat(" ", maxPayload+1), http.StatusRequestEntityTooLarge},
		{handler, `{"events":[{"name":"page_load"}]}`, http.StatusBadGateway},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/telemetry", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		tc.handler.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Errorf("got %d instead of %d", response.Code, tc.status)
		}
	}
	if !strings.Contains(log.String(), "status=307") || strings.Contains(log.String(), "private") {
		t.Errorf("collector rejection logged unsafe or insufficient details: %s", log.String())
	}
}
