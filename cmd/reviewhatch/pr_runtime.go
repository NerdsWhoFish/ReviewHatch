package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/prsource"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
	"github.com/NerdsWhoFish/ReviewHatch/internal/reviewtools"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func configurePullRequests(cfg config.Config, ops *review.Operations) {
	client := prsource.New(githubToken, ops.Tracer)
	ops.LoadPR = func(ctx context.Context, rawURL string) (prsource.Revision, error) {
		return client.Load(ctx, rawURL, func(ref prsource.Ref) bool {
			return cfg.GitHub.AllowsPrivate(ref.Owner, ref.Repo)
		})
	}
	ops.AuthorizePrivatePR = cfg.GitHub.AllowsPrivate
	ops.LoadPRDiscussion = client.Discussion
	ops.PRProgressDir = filepath.Join(filepath.Dir(cfg.DataDir), "github")
	ops.AnalyzePR = func(ctx context.Context, revision prsource.Revision, report func(string, review.PRToolsResult)) {
		analyzePullRequest(ctx, cfg, client, revision, ops.Tracer, report)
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

func analyzePullRequest(ctx context.Context, cfg config.Config, client *prsource.Client,
	revision prsource.Revision, tracer trace.Tracer, report func(string, review.PRToolsResult),
) {
	ctx, span := tracer.Start(ctx, "review.github.analyze")
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	key := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s:%s", revision.RepositoryID, revision.Ref.Number, revision.MergeBase, revision.Head)))
	directory := prSnapshotDirectory(cfg, hex.EncodeToString(key[:]))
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
		report("", review.PRToolsResult{Reason: "GitHub snapshots are unavailable for lint and code navigation."})
		return
	}
	report("", review.PRToolsResult{NavigationReady: true})
	findings, reasons := runPRLinters(ctx, snapshot, cfg.Linters, paths)
	if len(reasons) != 0 {
		span.SetStatus(codes.Error, "lint check unsuccessful")
	}
	reason := strings.Join(reasons, " ")
	for _, path := range paths {
		items := append(append([]review.Finding{}, findings[path]...), findings[""]...)
		report(path, review.PRToolsResult{NavigationReady: true, Findings: items, Reason: reason})
	}
}

func runPRLinters(ctx context.Context, snapshot *reviewtools.Snapshot, profiles []reviewtools.LintProfile,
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
			if total >= maxFindings {
				reasons = append(reasons, "Some lint findings exceed the display limit.")
				return byPath, reasons
			}
			if !knownPaths[finding.Path] {
				finding.Path, finding.Line, finding.Column = "", 0, 0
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
