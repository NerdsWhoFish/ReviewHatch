package prsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	maxResponse = 16 << 20
	maxArchive  = 128 << 20
	pageSize    = 100
	maxItems    = 3000
)

type Client struct {
	token   func(context.Context) (string, error)
	tracer  trace.Tracer
	http    *http.Client
	baseURL string
}

func New(token func(context.Context) (string, error), tracer trace.Tracer) *Client {
	if tracer == nil {
		tracer = noop.NewTracerProvider().Tracer("reviewhatch.github")
	}
	return &Client{
		token: token, tracer: tracer, baseURL: "https://api.github.com",
		http: &http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *Client) credential(ctx context.Context) string {
	if c.token == nil {
		return ""
	}
	token, err := c.token(ctx)
	if err != nil || strings.ContainsAny(token, "\r\n\x00") {
		return ""
	}
	return strings.TrimSpace(token)
}

type responseStatus int

func (s responseStatus) Error() string { return fmt.Sprintf("GitHub returned HTTP %d", s) }

func (c *Client) request(ctx context.Context, token, method, endpoint string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, body)
	if err != nil {
		return nil, errors.New("could not construct a GitHub request")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "ReviewRabbit")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(req.Header))
	return req, nil
}

func (c *Client) json(ctx context.Context, token, operation, endpoint string, input, output any) (_ http.Header, err error) {
	ctx, span := c.tracer.Start(ctx, "reviewhatch.github.read")
	defer span.End()
	span.SetAttributes(attribute.String("reviewhatch.github.operation", operation))
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, "github_read_failed")
		}
	}()
	method := http.MethodGet
	var body io.Reader
	if input != nil {
		encoded, encodeErr := json.Marshal(input)
		if encodeErr != nil {
			return nil, encodeErr
		}
		method, body = http.MethodPost, bytes.NewReader(encoded)
	}
	req, err := c.request(ctx, token, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not reach GitHub")
	}
	defer func() { _ = resp.Body.Close() }()
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
		return nil, ErrUnauthorized
	}
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		(resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "") {
		span.SetAttributes(attribute.Bool("reviewhatch.github.rate_limited", true))
		return nil, ErrRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseStatus(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, errors.New("could not read the GitHub response")
	}
	if len(data) > maxResponse {
		return nil, errTooLarge
	}
	if json.Unmarshal(data, output) != nil {
		return nil, errors.New("GitHub returned invalid data")
	}
	return resp.Header, nil
}

func hasNext(headers http.Header) bool {
	return strings.Contains(headers.Get("Link"), `rel="next"`)
}
