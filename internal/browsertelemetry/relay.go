// Package browsertelemetry accepts the browser SDK's same-origin RUM requests.
package browsertelemetry

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const maxPayload = 128 << 10

type Config struct {
	URL         string
	Origin      string
	Version     string
	Environment string
	Logger      *slog.Logger
	Tracer      trace.Tracer
}

type relay struct {
	config Config
	client http.Client
	slots  chan struct{}
}

var identity = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
var collectorPath = regexp.MustCompile(`^/collect/[A-Za-z0-9_-]{1,128}$`)

// New constructs a relay to mount behind the Inbox's browser authentication
// and same-origin write checks. A missing collector URL disables collection.
func New(config Config) (http.Handler, error) {
	if config.URL != "" {
		endpoint, err := serviceURL(config.URL)
		if err != nil || !collectorPath.MatchString(endpoint.EscapedPath()) {
			return nil, errors.New("browser telemetry URL must use the collector's /collect/<id> endpoint")
		}
		origin, err := serviceURL(config.Origin)
		if err != nil || origin.Path != "" {
			return nil, errors.New("browser telemetry origin must be an exact HTTPS origin")
		}
	}
	if !identity.MatchString(config.Version) {
		config.Version = "unknown"
	}
	if !identity.MatchString(config.Environment) {
		config.Environment = "local"
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	if config.Tracer == nil {
		config.Tracer = noop.NewTracerProvider().Tracer("reviewhatch.browser")
	}
	return &relay{
		config: config,
		client: http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		slots: make(chan struct{}, 4),
	}, nil
}

func serviceURL(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil || target.ForceQuery ||
		target.RawQuery != "" || target.Fragment != "" || strings.Contains(raw, "#") {
		return nil, errors.New("invalid browser telemetry URL")
	}
	ip, _ := netip.ParseAddr(target.Hostname())
	if target.Scheme != "https" && (target.Scheme != "http" || !ip.IsLoopback()) {
		return nil, errors.New("browser telemetry requires HTTPS")
	}
	return target, nil
}

type event struct {
	Name      string `json:"name"`
	Timestamp string `json:"timestamp,omitempty"`
}

type exception struct {
	Type      string            `json:"type"`
	Value     string            `json:"value,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
	Context   map[string]string `json:"context,omitempty"`
}

type measurement struct {
	Type      string             `json:"type"`
	Values    map[string]float64 `json:"values"`
	Timestamp string             `json:"timestamp,omitempty"`
}

type signals struct {
	Events       []event       `json:"events,omitempty"`
	Exceptions   []exception   `json:"exceptions,omitempty"`
	Measurements []measurement `json:"measurements,omitempty"`
}

type envelope struct {
	signals
	Meta map[string]map[string]string `json:"meta,omitempty"`
}

func (r *relay) sanitize(raw signals) envelope {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	clean := envelope{}
	for _, item := range raw.Events {
		if len(clean.Events) == 20 {
			break
		}
		if slices.Contains([]string{"page_load", "session_start", "session_resume", "session_extend"}, item.Name) {
			clean.Events = append(clean.Events, event{Name: item.Name, Timestamp: now})
		}
	}
	for _, item := range raw.Exceptions[:min(10, len(raw.Exceptions))] {
		kind := item.Type
		if !slices.Contains([]string{"TypeError", "RangeError", "ReferenceError", "SyntaxError", "URIError", "EvalError", "UnhandledRejection"}, kind) {
			kind = "Error"
		}
		entry := exception{Type: kind, Value: kind, Timestamp: now}
		operation := item.Context["operation"]
		if slices.Contains([]string{"app.render", "inbox.load", "inbox.notification", "review.load", "review.decision",
			"review.agent_reviewer_skip", "question.answer", "session.mode", "session.agent_reviewers", "session.close",
			"syntax.highlight", "navigation.inspect", "source.load"}, operation) {
			entry.Context = map[string]string{"operation": operation}
		}
		clean.Exceptions = append(clean.Exceptions, entry)
	}
	for _, item := range raw.Measurements {
		if len(clean.Measurements) == 10 {
			break
		}
		if item.Type != "web-vitals" {
			continue
		}
		values := make(map[string]float64)
		for _, key := range []string{"cls", "fcp", "fid", "inp", "lcp", "ttfb"} {
			value, ok := item.Values[key]
			if !ok {
				value, ok = item.Values[strings.ToUpper(key)]
			}
			if ok && value >= 0 && value <= 86_400_000 {
				values[key] = value
			}
		}
		if len(values) > 0 {
			clean.Measurements = append(clean.Measurements, measurement{Type: "web-vitals", Values: values, Timestamp: now})
		}
	}
	if len(clean.Events)+len(clean.Exceptions)+len(clean.Measurements) > 0 {
		clean.Meta = map[string]map[string]string{
			"app": {"name": "reviewhatch", "version": r.config.Version, "environment": r.config.Environment},
			"sdk": {"name": "reviewhatch-relay", "version": "1"},
		}
	}
	return clean
}

func (r *relay) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch request.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Enabled     bool   `json:"enabled"`
			Version     string `json:"version"`
			Environment string `json:"environment"`
		}{r.config.URL != "", r.config.Version, r.config.Environment})
	case http.MethodPost:
		r.collect(w, request)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (r *relay) collect(w http.ResponseWriter, request *http.Request) {
	if r.config.URL == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	contentType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxPayload))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var input signals
	if err != nil || json.Unmarshal(body, &input) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	safe := r.sanitize(input)
	if safe.Meta == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	payload, err := json.Marshal(safe)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var identifier [16]byte
	if _, err = rand.Read(identifier[:]); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	ctx, span := r.config.Tracer.Start(request.Context(), "browser.telemetry.forward",
		trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	outgoing, err := http.NewRequestWithContext(ctx, http.MethodPost, r.config.URL, bytes.NewReader(payload))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	outgoing.Header.Set("Content-Type", "application/json")
	outgoing.Header.Set("Origin", r.config.Origin)
	outgoing.Header.Set("X-Faro-Session-Id", hex.EncodeToString(identifier[:]))
	spanContext := span.SpanContext()
	correlation := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: spanContext.TraceID(), SpanID: spanContext.SpanID(), TraceFlags: spanContext.TraceFlags(),
	})
	propagation.TraceContext{}.Inject(trace.ContextWithSpanContext(ctx, correlation), propagation.HeaderCarrier(outgoing.Header))
	response, err := r.client.Do(outgoing)
	if err == nil {
		defer func() { _ = response.Body.Close() }()
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
		if response.StatusCode == http.StatusAccepted {
			if len(safe.Exceptions) > 0 {
				r.config.Logger.ErrorContext(ctx, "browser operation failed", "operation", "browser.error", "count", len(safe.Exceptions))
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		r.config.Logger.ErrorContext(ctx, "browser telemetry collector rejected delivery", "status", response.StatusCode)
	} else {
		r.config.Logger.ErrorContext(ctx, "browser telemetry delivery failed")
	}
	span.SetStatus(codes.Error, "browser telemetry delivery failed")
	w.WriteHeader(http.StatusBadGateway)
}
