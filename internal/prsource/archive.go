package prsource

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var ErrArchiveLimit = errors.New("GitHub source archive exceeds the compressed size limit")

// Archive opens an immutable, bounded tar.gz stream. The caller closes it.
func (c *Client) Archive(ctx context.Context, revision Revision, side string) (_ io.ReadCloser, err error) {
	ctx, span := c.tracer.Start(ctx, "reviewhatch.github.archive")
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, "github_archive_failed")
			span.End()
		}
	}()
	repo, sha, nonPublic := revision.Ref, revision.MergeBase, revision.Private
	switch side {
	case "old":
	case "new":
		sha = revision.Head
		if revision.headRepo.ID != 0 {
			repo = revision.headRepo.ref()
			nonPublic = revision.headRepo.nonPublic()
		}
	default:
		return nil, errors.New("invalid GitHub archive side")
	}
	if !validRepository(repo.Owner, repo.Repo) || !shaPattern.MatchString(sha) {
		return nil, errors.New("a GitHub archive requires a verified repository and full commit SHA")
	}
	// A public repository can become private before archive download.
	var token string
	if nonPublic {
		token = c.credential(ctx)
	}
	req, err := c.request(ctx, token, http.MethodGet, repo.repoPath()+"/tarball/"+sha, nil)
	if err != nil {
		return nil, err
	}
	client := *c.http
	client.Timeout = 60 * time.Second
	client.CheckRedirect = archiveRedirect
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not download the GitHub archive")
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxArchive {
		_ = resp.Body.Close()
		if resp.ContentLength > maxArchive {
			return nil, ErrArchiveLimit
		}
		return nil, responseStatus(resp.StatusCode)
	}
	return &archiveStream{body: resp.Body, remaining: maxArchive, span: span}, nil
}

func archiveRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || req.URL.Scheme != "https" ||
		req.URL.User != nil || (req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com") {
		return errors.New("untrusted GitHub archive redirect")
	}
	if len(via) > 0 && req.URL.Host != via[0].URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}

type archiveStream struct {
	body      io.ReadCloser
	remaining int64
	span      trace.Span
}

func (s *archiveStream) Read(p []byte) (int, error) {
	if s.remaining < 0 {
		return 0, ErrArchiveLimit
	}
	if int64(len(p)) > s.remaining+1 {
		p = p[:s.remaining+1]
	}
	n, err := s.body.Read(p)
	s.remaining -= int64(n)
	if s.remaining < 0 {
		s.span.SetStatus(codes.Error, "github_archive_limit")
		return 0, ErrArchiveLimit
	}
	if err != nil && !errors.Is(err, io.EOF) {
		s.span.SetStatus(codes.Error, "github_archive_read_failed")
		return n, errors.New("reading the GitHub archive failed")
	}
	return n, err
}

func (s *archiveStream) Close() error {
	s.span.End()
	return s.body.Close()
}
