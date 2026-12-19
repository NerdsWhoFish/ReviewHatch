package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func configurePullRequests(cfg config.Config, ops *review.Operations) {
	client := prsource.New(githubToken, ops.Tracer)
	allowPrivate := func(ref prsource.Ref) bool {
		return cfg.GitHub.AllowsPrivate(ref.Owner, ref.Repo)
	}
	ops.LoadPR = func(ctx context.Context, rawURL string) (prsource.Revision, error) {
		return client.Load(ctx, rawURL, allowPrivate)
	}
	ops.AuthorizePrivatePR = cfg.GitHub.AllowsPrivate
	ops.LoadPRDiscussion = func(ctx context.Context, revision prsource.Revision) ([]prsource.Note, error) {
		return client.Discussion(ctx, revision, allowPrivate)
	}
	ops.PRProgressDir = filepath.Join(filepath.Dir(cfg.DataDir), "github")
	ops.AnalyzePR = func(ctx context.Context, revision prsource.Revision, report func(string, review.AdvisoryToolsResult)) {
		analyzePullRequest(ctx, cfg, client, revision, ops.Logger, ops.Tracer, report)
	}
}

func githubToken(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com")
	command.Env = append(command.Environ(), "GH_PROMPT_DISABLED=1")
	command.Stderr = io.Discard
	output, err := command.Output()
	token := strings.TrimSpace(string(output))
	if err != nil || token == "" || len(token) > 4096 || strings.ContainsAny(token, " \t\r\n") {
		return "", errors.New("GitHub CLI authentication is unavailable")
	}
	return token, nil
}

func prSnapshotDirectory(cfg config.Config, key string) string {
	return filepath.Join(cfg.DataDir, "snapshots", "pr-source-"+key)
}

func prSnapshotPath(item review.Review, side, path string) string {
	if pr := item.PullRequest; pr != nil && side == "old" && path == pr.Path && pr.PreviousPath != "" {
		return pr.PreviousPath
	}
	return path
}

func analyzePullRequest(ctx context.Context, cfg config.Config, client *prsource.Client, revision prsource.Revision,
	logger *slog.Logger, tracer trace.Tracer, report func(string, review.AdvisoryToolsResult),
) {
	ctx, span := tracer.Start(ctx, "review.github.analyze")
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	directory := prSnapshotDirectory(cfg, revision.SnapshotKey())
	paths := make([]string, 0, len(revision.Files))
	verified := reviewtools.PRSnapshotFiles{Before: make(map[string]string), After: make(map[string]string)}
	for _, file := range revision.Files {
		paths = append(paths, file.Path)
		if file.Before != nil {
			path := file.Path
			if file.PreviousPath != "" {
				path = file.PreviousPath
			}
			verified.Before[path] = *file.Before
		}
		if file.After != nil {
			verified.After[file.Path] = *file.After
		}
	}
	snapshot, err := reviewtools.CapturePRSnapshot(ctx, directory, paths, verified, func(ctx context.Context, side string) (io.ReadCloser, error) {
		return client.Archive(ctx, revision, side)
	})
	if err != nil {
		span.SetStatus(codes.Error, "snapshot unavailable")
		reason := "GitHub snapshots are unavailable for lint and code navigation."
		if errors.Is(err, reviewtools.ErrPRArchiveLimit) || errors.Is(err, prsource.ErrArchiveLimit) {
			reason = "The GitHub source archive exceeds the per-revision limit for lint and code navigation."
		}
		report("", review.AdvisoryToolsResult{Reason: reason})
		return
	}
	report("", review.AdvisoryToolsResult{NavigationReady: true})
	findings, reasons := runAdvisoryLinters(ctx, snapshot, cfg.Linters, paths)
	if len(reasons) != 0 {
		span.SetStatus(codes.Error, "lint check unsuccessful")
	}
	reason := strings.Join(reasons, " ")
	for _, path := range paths {
		items := append(append([]review.Finding{}, findings[path]...), findings[""]...)
		report(path, review.AdvisoryToolsResult{NavigationReady: true, Findings: items, Reason: reason})
	}
	total := 0
	for _, items := range findings {
		total += len(items)
	}
	traceContext := span.SpanContext()
	logger.InfoContext(ctx, "Finished GitHub PR advisory lint",
		"findings", total, "failures", len(reasons),
		"trace_id", traceContext.TraceID().String(), "span_id", traceContext.SpanID().String())
}

func runAdvisoryLinters(ctx context.Context, snapshot *reviewtools.Snapshot, profiles []reviewtools.LintProfile,
	paths []string,
) (map[string][]review.Finding, []string) {
	const maxFindings = 2048
	byPath := make(map[string][]review.Finding)
	knownPaths := make(map[string]bool, len(paths))
	for _, path := range paths {
		knownPaths[path] = true
	}
	var reasons []string
	total := 0
	for _, profile := range profiles {
		if profile.Disabled {
			continue
		}
		findings, err := reviewtools.Lint(ctx, snapshot, []reviewtools.LintProfile{profile})
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("Lint check %s could not finish.", profile.Name))
		}
		for _, finding := range findings {
			if finding.Path != "" && !knownPaths[finding.Path] {
				continue
			}
			if total >= maxFindings {
				reasons = append(reasons, "Some lint findings exceed the display limit.")
				return byPath, reasons
			}
			finding.Blocking = false
			byPath[finding.Path] = append(byPath[finding.Path], review.Finding(finding))
			total++
		}
		if ctx.Err() != nil {
			break
		}
	}
	return byPath, reasons
}
