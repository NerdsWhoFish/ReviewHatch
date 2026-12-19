package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/browsertelemetry"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/prompts"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/telemetry"
	"github.com/NerdsWhoFish/ReviewRabbit/web"
	"golang.org/x/sync/errgroup"
)

func serveWith(logger *slog.Logger) func(context.Context, config.Config) error {
	return func(ctx context.Context, cfg config.Config) error {
		return serve(ctx, logger, cfg)
	}
}

func serve(ctx context.Context, logger *slog.Logger, cfg config.Config) error {
	listener, err := server.Listen(cfg.Listen.Address, cfg.Listen.Port)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	bound := listener.Addr().(*net.TCPAddr).AddrPort()
	address := bound.Addr().Unmap()
	inboxAddress := address
	if address == netip.IPv4Unspecified() {
		inboxAddress = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	}
	inboxURL := "http://" + netip.AddrPortFrom(inboxAddress, bound.Port()).String()
	if _, err := os.Lstat(cfg.PromptsDir); errors.Is(err, os.ErrNotExist) {
		if err := (prompts.Library{Dir: cfg.PromptsDir}).Seed(); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	diagnostics, err := telemetry.New(ctx, logger, cfg.Telemetry.Endpoint)
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := diagnostics.Shutdown(shutdownCtx); err != nil {
			logger.Warn("OpenTelemetry shutdown could not flush all signals")
		}
	}()
	ops, closeNavigation := reviewOperations(cfg)
	defer closeNavigation()
	ops.Logger, ops.Tracer = diagnostics.Logger(), diagnostics.Tracer()
	configurePullRequests(cfg, &ops)
	assets := web.Assets()
	if runtime.GOOS == "darwin" && assets != nil && (cfg.Inbox.AutoOpen == nil || *cfg.Inbox.AutoOpen) {
		ops.OpenInbox = func(ctx context.Context) error {
			return exec.CommandContext(ctx, "/usr/bin/open", inboxURL+"/").Run()
		}
	}
	ops.LookupCodexTitle = func(ctx context.Context, session review.Session) (string, error) {
		return codexTitle(ctx, cfg.Agent.CodexSocket, session)
	}
	ops.WatchQuestion = func(ctx context.Context, session review.Session, call review.NativeQuestionCall, publish review.PublishQuestion) (review.QuestionResolution, error) {
		return watchCodexQuestion(ctx, cfg, session, call, publish)
	}
	service, err := review.OpenService(cfg.DataDir, ops)
	if err != nil {
		return err
	}
	defer func() { _ = service.Close() }()
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "snapshots"), 0700); err != nil {
		return err
	}

	agent, err := server.ListenUnix(cfg.Agent.Socket)
	if err != nil {
		return err
	}
	defer func() { _ = agent.Close() }()
	browserSignals, err := browsertelemetry.New(browsertelemetry.Config{
		URL: cfg.Telemetry.BrowserEndpoint, Origin: cfg.Telemetry.BrowserOrigin, Version: appVersion(),
		Environment: cfg.Telemetry.BrowserEnvironment, Logger: diagnostics.Logger(), Tracer: diagnostics.Tracer(),
	})
	if err != nil {
		return err
	}
	frontend := http.NewServeMux()
	frontend.Handle("/api/telemetry", browserSignals)
	frontend.Handle("/", server.Handler(assets))
	group, run := errgroup.WithContext(ctx)
	start := func(listener net.Listener, handler http.Handler) {
		group.Go(func() error {
			return server.Serve(run, listener, handler)
		})
	}
	if cfg.Remote.Origin != "" {
		origin, err := url.Parse(cfg.Remote.Origin)
		if err != nil {
			return err
		}
		remote, err := server.ListenUnix(cfg.Remote.Socket)
		if err != nil {
			return err
		}
		defer func() { _ = remote.Close() }()
		start(remote, diagnostics.Handler(service.Browser(frontend, review.BrowserAccess{ProxyOrigin: origin})))
	}
	start(listener, diagnostics.Handler(service.Browser(frontend, review.BrowserAccess{ListenAddress: address})))
	start(agent, diagnostics.AgentHandler(service.AgentAPI()))
	group.Go(func() error {
		service.RefreshNativeTitles(run)
		return nil
	})
	group.Go(func() error {
		service.Deliver(run, func(ctx context.Context, session review.Session, feedback review.Feedback) string {
			return wakeAgent(ctx, cfg.Agent.CodexSocket, session, feedback)
		})
		return nil
	})
	access := "loopback"
	if !address.IsLoopback() {
		access = "trusted_lan"
	}
	logger.Info("ReviewRabbit is listening", "url", inboxURL, "listen_address", listener.Addr().String(), "access", access)
	return group.Wait()
}

var releaseVersion string

func appVersion() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "development"
}

func reviewOperations(cfg config.Config) (review.Operations, func()) {
	runtime := reviewRuntime{cfg: cfg, navigator: reviewtools.NewNavigator(cfg.LanguageServers)}
	reviewers := newReviewerRuntime(cfg.Agent.Socket)
	theme := cfg.Inbox.SelectedTheme()
	return review.Operations{
		DefaultMode:          cfg.Agent.DefaultMode,
		ProjectDefaultMode:   func(root string) string { return cfg.Project(root).DefaultMode },
		RecentActivityLimit:  cfg.Inbox.RecentActivityLimit,
		HistoryRetentionDays: cfg.Inbox.HistoryRetentionDays,
		ReviewSound:          cfg.Inbox.ReviewSound,
		WrapLines:            cfg.Inbox.WrapLines,
		ReviewWrapLines: func(session review.Session, item review.Review) *bool {
			return cfg.Project(projectForReview(session, item)).WrapLines
		},
		Theme:              review.ThemeSettings{Base: theme.Base, Colors: theme.Colors},
		AuthorizeRoot:      cfg.AuthorizedRoot,
		AuthenticateNative: func(session review.Session) bool { return authenticatedNativeHook(cfg, session) },
		LoadLocalChange:    runtime.loadLocalChange,
		AuthorizeScopedEdit: func(session review.Session, scope string, files []review.File) bool {
			return authenticatedNativeHook(cfg, session) && authorizedScopedFiles(cfg, scope, files)
		},
		ReviewPathsAllowed:  runtime.reviewPathsAllowed,
		Check:               runtime.check,
		CheckLSP:            runtime.checkEditLSP,
		CaptureDeferredEdit: runtime.captureDeferredEdit,
		CheckTurn:           runtime.checkTurn,
		Baseline:            runtime.baseline,
		ApplyHeldEdit:       runtime.applyHeldEdit,
		Render: func(session review.Session, item review.Review, delivery review.Delivery) (string, error) {
			return renderFeedback(cfg.PromptsDir, session, item, delivery)
		},
		HasLanguageServer:  runtime.hasLanguageServer,
		AnalyzeLocalChange: runtime.analyzeLocalChange,
		NavigationLimited:  runtime.navigationLimited,
		Navigate:           runtime.navigate,
		ReadSource:         runtime.readSource,
		ReviewerProfiles: func(root string) []review.ReviewerProfile {
			profiles := cfg.Project(root).AgentReviews
			result := make([]review.ReviewerProfile, 0, len(profiles))
			for _, profile := range profiles {
				result = append(result, review.ReviewerProfile{
					Name: profile.Name, Harness: profile.Harness, Model: profile.Model, Effort: profile.Effort,
					Description: profile.Description, Prompt: profile.Prompt, MaxTurns: profile.MaxTurns,
					TimeoutSeconds: profile.TimeoutSeconds, EnabledByDefault: profile.Enabled,
				})
			}
			return result
		},
		RunReviewerTurn: reviewers.run,
		CloseReviewer:   reviewers.close,
	}, func() {
		reviewers.shutdown()
		runtime.navigator.Close()
	}
}

type reviewRuntime struct {
	cfg       config.Config
	navigator *reviewtools.Navigator
}

func (r reviewRuntime) snapshotPath(item review.Review) string {
	if item.PullRequest != nil {
		return prSnapshotDirectory(r.cfg, item.PullRequest.SnapshotKey)
	}
	return filepath.Join(r.cfg.DataDir, "snapshots", item.ID)
}

// Pull request reviews use operator settings, never a local project's.
func projectForReview(session review.Session, item review.Review) string {
	if item.PullRequest != nil {
		return ""
	}
	return session.Root
}

func (r reviewRuntime) loadLocalChange(ctx context.Context, session review.Session, base string) (review.LocalChangeSet, error) {
	if _, err := r.cfg.AuthorizedRoot(session.Root); err != nil {
		return review.LocalChangeSet{}, review.ErrForbidden
	}
	change, err := reviewtools.CollectLocalChange(ctx, session.Root, base)
	if err != nil {
		return review.LocalChangeSet{}, review.LocalChangeInputError(err.Error())
	}
	result := review.LocalChangeSet{Base: change.Base, MergeBase: change.MergeBase, Notes: change.Notes, Committed: change.Committed}
	for _, file := range change.Files {
		result.Files = append(result.Files, review.File(file))
	}
	return result, nil
}

func (r reviewRuntime) reviewPathsAllowed(session review.Session, scope string, files []review.File) bool {
	root, err := reviewScopeRoot(session.Root, scope)
	if err != nil {
		return false
	}
	for _, file := range files {
		if allowedReviewPath(r.cfg, filepath.Join(root, file.Path)) != nil {
			return false
		}
	}
	return true
}

func (r reviewRuntime) check(ctx context.Context, session review.Session, item review.Review) ([]review.Finding, error) {
	revision, err := r.captureEdit(ctx, session, item)
	if err != nil {
		return nil, err
	}
	return r.lintRevision(ctx, session, revision)
}

func (r reviewRuntime) captureDeferredEdit(ctx context.Context, session review.Session, item review.Review) error {
	_, err := r.captureEdit(ctx, session, item)
	return err
}

func (r reviewRuntime) captureEdit(ctx context.Context, session review.Session, item review.Review) (reviewtools.Revision, error) {
	revision, err := toRevision(r.cfg, session, item)
	if err != nil {
		return revision, reviewtools.CheckFailure("workspace authorization", err)
	}
	_, err = reviewtools.CaptureForReview(ctx, r.snapshotPath(item), revision, r.cfg.Project(session.Root).LanguageServers)
	if err != nil {
		return revision, reviewtools.CheckFailure("review snapshot", err)
	}
	return revision, nil
}

func (r reviewRuntime) checkTurn(ctx context.Context, session review.Session, scopes map[string][]string) ([]review.Finding, error) {
	var findings []review.Finding
	var revisions []reviewtools.Revision
	for _, scope := range slices.Sorted(maps.Keys(scopes)) {
		item := review.Review{Scope: scope}
		for _, path := range scopes[scope] {
			item.Files = append(item.Files, review.File{Path: path})
		}
		if !r.reviewPathsAllowed(session, scope, item.Files) {
			return nil, reviewtools.CheckFailure("workspace authorization", review.ErrForbidden)
		}
		revision, err := toRevision(r.cfg, session, item)
		if err != nil {
			return nil, reviewtools.CheckFailure("workspace authorization", err)
		}
		revision, err = reviewtools.ReadLintTargets(ctx, revision)
		if err != nil {
			return nil, reviewtools.CheckFailure("lint workspace preparation", err)
		}
		revisions = append(revisions, revision)
	}
	for _, revision := range revisions {
		result, err := r.lintRevision(ctx, session, revision)
		findings = append(findings, result...)
		if err != nil {
			return findings, err
		}
	}
	for _, revision := range revisions {
		if err := reviewtools.CheckBaseline(revision); err != nil {
			return findings, reviewtools.CheckFailure("workspace changed during turn lint", err)
		}
	}
	return findings, nil
}

func (r reviewRuntime) lintRevision(ctx context.Context, session review.Session, revision reviewtools.Revision) ([]review.Finding, error) {
	var findings []reviewtools.Finding
	var err error
	if revision.FilesOnly {
		findings, err = lintScopedEdit(ctx, r.cfg, session.Root, revision)
		if err != nil {
			err = reviewtools.CheckFailure("lint workspace preparation", err)
		}
	} else {
		findings, err = reviewtools.LintScopedProject(ctx, revision, r.cfg.Project(session.Root).Linters)
	}
	results := make([]review.Finding, 0, len(findings))
	for _, finding := range findings {
		results = append(results, review.Finding(finding))
	}
	return results, err
}

func (r reviewRuntime) baseline(session review.Session, item review.Review) error {
	revision, err := toRevision(r.cfg, session, item)
	if err != nil {
		return err
	}
	return reviewtools.CheckBaseline(revision)
}

func (r reviewRuntime) applyHeldEdit(ctx context.Context, session review.Session, item review.Review) (review.Application, error) {
	revision, err := toRevision(r.cfg, session, item)
	if err != nil {
		return review.Application{}, err
	}
	applied, err := reviewtools.ApplyHeld(ctx, revision)
	report := review.Application{Files: make([]review.FileApplication, 0, len(applied))}
	for i, landed := range applied {
		report.Files = append(report.Files, review.FileApplication{Path: item.Files[i].Path, Applied: landed})
	}
	return report, err
}

func (r reviewRuntime) hasLanguageServer(session review.Session, item review.Review, path string) bool {
	if item.LocalChange != nil && reviewtools.IsBinaryLocalChange(item.LocalChange.Notes[path]) {
		return false
	}
	return reviewtools.HasLanguageServer(r.cfg.Project(projectForReview(session, item)).LanguageServers, path)
}

func (r reviewRuntime) analyzeLocalChange(ctx context.Context, session review.Session, item review.Review, report func(review.AdvisoryToolsResult)) {
	project := r.cfg.Project(session.Root)
	usesTools := slices.ContainsFunc(item.Files, func(file review.File) bool {
		return !reviewtools.IsBinaryLocalChange(item.LocalChange.Notes[file.Path]) &&
			(reviewtools.HasLanguageServer(project.LanguageServers, file.Path) ||
				reviewtools.HasLinter(project.Linters, file.Path))
	})
	if !usesTools || ctx.Err() != nil {
		return
	}
	if _, err := r.cfg.AuthorizedRoot(session.Root); err != nil {
		report(review.AdvisoryToolsResult{Reason: "The local project is unavailable for lint and code navigation."})
		return
	}
	change := reviewtools.LocalChange{MergeBase: item.LocalChange.MergeBase, Notes: item.LocalChange.Notes}
	paths := make([]string, 0, len(item.Files))
	for _, file := range item.Files {
		change.Files = append(change.Files, reviewtools.File(file))
		paths = append(paths, file.Path)
	}
	directory := r.snapshotPath(item)
	snapshot, err := reviewtools.OpenSnapshot(directory)
	if err != nil {
		snapshot, err = reviewtools.CaptureLocalChangeSnapshot(ctx, directory, session.Root, change)
	}
	if err != nil {
		report(review.AdvisoryToolsResult{Reason: "The local snapshot is unavailable for lint and code navigation."})
		return
	}
	report(review.AdvisoryToolsResult{NavigationReady: true})
	byPath, reasons := runAdvisoryLinters(ctx, snapshot, project.Linters, paths)
	findings := byPath[""]
	for _, path := range paths {
		findings = append(findings, byPath[path]...)
	}
	report(review.AdvisoryToolsResult{NavigationReady: true, Findings: findings, Reason: strings.Join(reasons, " ")})
}

func (r reviewRuntime) navigationLimited(item review.Review) bool {
	snapshot, err := reviewtools.OpenSnapshot(r.snapshotPath(item))
	return err == nil && snapshot.NavigationLimited()
}

func (r reviewRuntime) authorizedSnapshot(session review.Session, item review.Review) (*reviewtools.Snapshot, error) {
	if _, err := r.cfg.AuthorizedRoot(session.Root); err != nil {
		return nil, review.ErrForbidden
	}
	snapshot, err := reviewtools.OpenSnapshot(r.snapshotPath(item))
	if err != nil {
		return nil, review.ErrNotFound
	}
	return snapshot, nil
}

func (r reviewRuntime) navigate(ctx context.Context, session review.Session, item review.Review, input review.Navigation) (any, error) {
	snapshot, err := r.authorizedSnapshot(session, item)
	if err != nil {
		return nil, err
	}
	project := projectForReview(session, item)
	request := reviewtools.NavigationRequest{
		Path: prSnapshotPath(item, input.Side, input.Path), Side: input.Side, Line: input.Line, Column: input.Column,
		Action: input.Action, NewName: input.NewName,
	}
	// Pull request code is another author's, so its caches stay private.
	if item.PullRequest == nil {
		request.ToolCache = filepath.Join(r.cfg.DataDir, "tool-cache")
	}
	return r.navigator.NavigateProject(ctx, snapshot, request, project, r.cfg.Project(project).LanguageServers)
}

func (r reviewRuntime) readSource(_ context.Context, session review.Session, item review.Review, side, path string) (string, error) {
	snapshot, err := r.authorizedSnapshot(session, item)
	if err != nil {
		return "", err
	}
	source, err := snapshot.ReadFile(side, prSnapshotPath(item, side, path))
	if err != nil {
		return "", review.ErrNotFound
	}
	return string(source), nil
}

func toRevision(cfg config.Config, session review.Session, item review.Review) (reviewtools.Revision, error) {
	if _, err := cfg.AuthorizedRoot(session.Root); err != nil {
		return reviewtools.Revision{}, err
	}
	root, err := reviewScopeRoot(session.Root, item.Scope)
	if err != nil || (item.Scope != "" && !authorizedScopedFiles(cfg, item.Scope, item.Files)) {
		return reviewtools.Revision{}, review.ErrForbidden
	}
	revision := reviewtools.Revision{Root: root, FilesOnly: item.Scope != "", ToolCache: filepath.Join(cfg.DataDir, "tool-cache"),
		Files: make([]reviewtools.File, 0, len(item.Files))}
	for _, file := range item.Files {
		revision.Files = append(revision.Files, reviewtools.File(file))
	}
	return revision, nil
}

func renderFeedback(dir string, session review.Session, item review.Review, delivery review.Delivery) (string, error) {
	vars := prompts.Variables{SessionID: session.ID, ReviewID: item.ID, Revision: item.Revision,
		DeliveryID: delivery.ID, Message: item.Reason, Feedback: delivery.Rendered}
	for _, comment := range delivery.Comments {
		vars.Comments = append(vars.Comments, prompts.Comment{Path: comment.Path, Side: comment.Side,
			Line: comment.Line, EndLine: comment.EndLine, Text: comment.Body})
	}
	for _, finding := range item.Findings {
		vars.Findings = append(vars.Findings, prompts.Finding{Linter: finding.Linter, File: finding.Path,
			Line: finding.Line, Column: finding.Column, Rule: finding.Rule, Severity: finding.Severity, Message: finding.Message})
	}
	library := prompts.Library{Dir: dir}
	event := prompts.Event(delivery.Event)
	requireMessage := false
	switch {
	case delivery.Event == review.PRQuestionEvent && item.PullRequest != nil:
		pr := item.PullRequest
		vars.Message = fmt.Sprintf("The reviewer sent questions or notes while reviewing pull request %s at %s, file %s. Respond to the reviewer in this session and wait for a separate review decision.", pr.URL, pr.Head, pr.Path)
		event, requireMessage = prompts.ReviewFeedback, true
	case delivery.Event == review.EditQuestionEvent:
		vars.Message = "The reviewer asked a question about this edit. Answer in this session. Wait for a separate review decision before trying to apply the edit."
		event, requireMessage = prompts.ReviewFeedback, true
	case delivery.Event == review.LSPCheckEvent:
		event, requireMessage = prompts.LintIssue, true
	case delivery.Event == review.LocalChangeQuestionEvent:
		vars.Message = "The reviewer asked a question about the full local change. Answer in this session and wait for a separate decision before publishing."
		event, requireMessage = prompts.ReviewFeedback, true
	case delivery.Event == review.LocalChangeDecisionEvent:
		vars.Message = "The reviewer requested changes to the full local change. Address the feedback and submit a fresh full-change review before publishing."
		if item.Status == review.Approved {
			vars.Message = "The reviewer approved the full local change. Run reviewrabbit agent change-status " + item.ID + " before publishing, and proceed only if readyToPublish is true."
		}
		event, requireMessage = prompts.ReviewFeedback, true
	case event == prompts.ApprovedWithNotes && item.Status == review.Approved:
		vars.Message = "The reviewer approved this revision after the hook ended. The original edit stayed blocked. If the edit is still needed, verify the current files and submit a new edit through the normal review gate."
		event, requireMessage = prompts.ReviewFeedback, true
	}
	body, err := library.Render(event, vars)
	if err == nil && requireMessage && !strings.Contains(body, vars.Message) {
		body = vars.Message + "\n\n" + body
	}
	return body, err
}
