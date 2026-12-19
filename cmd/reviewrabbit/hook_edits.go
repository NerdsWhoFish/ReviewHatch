package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func previewEdit(cfg config.Config, event agenthook.Event, root string) (nativeEditPreview, error) {
	prepared, err := prepareHookFiles(cfg, event, root)
	if err != nil {
		if reason, ok := agenthook.PreviewFailureReason(err); ok {
			return nativeEditPreview{}, hookFailure("ReviewRabbit could not preview the edit because " + reason + ".")
		}
		if errors.Is(err, review.ErrForbidden) {
			return nativeEditPreview{}, hookFailure("ReviewRabbit could not authorize an edit target. Check the project scope and path restrictions.")
		}
		return nativeEditPreview{}, hookFailure("ReviewRabbit could not prepare the edit preview. Check the edit and its target files.")
	}
	return prepared, nil
}

func prepareEdit(ctx context.Context, cfg config.Config, event agenthook.Event, root string, response hookResponse, prepared nativeEditPreview) (hookResponse, error) {
	payload := sha256.Sum256(event.ToolInput)
	edit := review.Proposal{RequestID: event.EditKey(), Kind: "edit", Title: editTitle(prepared.files), PayloadDigest: hex.EncodeToString(payload[:]), Scope: prepared.scope, ReserveFeedback: true,
		NativeTurnID: event.TurnID, NativePartial: prepared.partial,
		NoteKey:  event.PatchNoteKey(prepared.scope, prepared.files),
		Subagent: subagentLabel(ctx, cfg.Agent.CodexSocket, root, event),
		Files:    make([]review.File, 0, len(prepared.files))}
	for _, file := range prepared.files {
		edit.Files = append(edit.Files, review.File(file))
	}
	var verdict review.Verdict
	err := response.client.held().withDetails().send(ctx, "reviews", edit, &verdict)
	if err != nil {
		if detail, ok := errors.AsType[agentStatusDetail](err); ok &&
			detail.status == agentStatus(http.StatusConflict) && detail.code == review.EditQueueConflictCode {
			return response, hookFailure("ReviewRabbit could not accept this edit. " + detail.text)
		}
		return response, brokerFailure("review submission", err)
	}
	if verdict.Queued {
		response.Deny = true
		response.Feedback = fmt.Sprintf("ReviewRabbit queued this edit and is letting the hook return so you can continue. "+
			"The queue contains %d edit calls and their changes are still off disk. "+
			"Run reviewrabbit queue resume when the batch is ready for checks and review.", verdict.QueuedEdits)
		return response, nil
	}
	if verdict.Released {
		response, err := rememberRelease(ctx, cfg, event, response, verdict, edit)
		if err != nil {
			return response, hookFailure("ReviewRabbit could not record the release receipt. Check permissions and free space in the private integration data directory.")
		}
		return response, nil
	}
	response.Deny = true
	if verdict.FeedbackID != "" {
		err := response.claim(ctx, verdict.FeedbackID)
		if err != nil {
			// The stored feedback stays pending when its template cannot render.
			return response, nil
		}
	}
	return response, nil
}

type releaseReceipt struct {
	Verdict review.Verdict    `json:"verdict"`
	Targets map[string]string `json:"targets"`
	Scope   string            `json:"scope,omitempty"`
	Input   string            `json:"input,omitempty"`
}

func rememberRelease(ctx context.Context, cfg config.Config, event agenthook.Event, response hookResponse, verdict review.Verdict, edit review.Proposal) (hookResponse, error) {
	targets := make(map[string]string, len(edit.Files))
	for _, file := range edit.Files {
		targets[file.Path] = ""
		if file.After != nil {
			sum := sha256.Sum256([]byte(*file.After))
			targets[file.Path] = hex.EncodeToString(sum[:])
		}
	}
	encoded, err := json.Marshal(releaseReceipt{Verdict: verdict, Targets: targets, Scope: edit.Scope, Input: event.InputDigest()})
	if err != nil {
		return response, err
	}
	dir := filepath.Join(cfg.DataDir, "released")
	if err := writePrivateOnce(dir, event.EditKey(), encoded); err != nil {
		_ = reportApplication(ctx, response.client, verdict, false)
		return response, err
	}
	return response, nil
}

func editTitle(files []agenthook.File) string {
	if len(files) == 1 {
		name := []rune(filepath.Base(files[0].Path))
		return "Edit " + string(name[:min(55, len(name))])
	}
	return fmt.Sprintf("Edit %d files", len(files))
}

func finishEdit(ctx context.Context, cfg config.Config, event agenthook.Event, root string, client agentClient) error {
	path := filepath.Join(cfg.DataDir, "released", event.EditKey())
	data, err := readPrivate(path, 2<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var receipt releaseReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return err
	}
	report := applicationReport{Revision: receipt.Verdict.Revision, ApplyMember: receipt.Verdict.ApplyMember}
	if targetRoot, err := reviewScopeRoot(root, receipt.Scope); err == nil {
		report.Files = releaseMatches(targetRoot, receipt.Targets)
	}
	report.Applied = event.Name == agenthook.PostToolUse && len(report.Files) == len(receipt.Targets) && len(report.Files) != 0
	for _, file := range report.Files {
		report.Applied = report.Applied && file.Applied
	}
	// A concurrent hook's updatedInput can change the write after review.
	report.InputChanged = receipt.Input != "" && event.InputDigest() != receipt.Input
	if err := reportFileApplication(ctx, client, receipt.Verdict, report); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type appliedFile struct {
	Path    string `json:"path"`
	Applied bool   `json:"applied"`
}

type applicationReport struct {
	Revision     string        `json:"revision"`
	Applied      bool          `json:"applied"`
	Files        []appliedFile `json:"files,omitempty"`
	InputChanged bool          `json:"inputChanged,omitempty"`
	ApplyMember  string        `json:"applyMember,omitempty"`
}

func releaseMatches(directory string, targets map[string]string) []appliedFile {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	files := make([]appliedFile, 0, len(targets))
	for path, expected := range targets {
		files = append(files, appliedFile{Path: path, Applied: matchesTarget(root, path, expected)})
	}
	return files
}

// reportFileApplication falls back to the original body for a broker that
// rejects the per-file fields as unknown.
func reportFileApplication(ctx context.Context, client agentClient, verdict review.Verdict, report applicationReport) error {
	if !validRecordID(verdict.ID) {
		return errors.New("invalid released review ID")
	}
	err := client.send(ctx, "reviews/"+verdict.ID+"/applied", report, nil)
	if report.ApplyMember == "" && errors.Is(err, agentStatus(http.StatusBadRequest)) && (len(report.Files) != 0 || report.InputChanged) {
		return reportApplication(ctx, client, verdict, report.Applied)
	}
	return err
}

func matchesTarget(root *os.Root, path, expected string) bool {
	info, err := root.Lstat(path)
	if expected == "" {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return false
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return false
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, (8<<20)+1))
	return err == nil && n <= 8<<20 && hex.EncodeToString(hash.Sum(nil)) == expected
}

func reportApplication(ctx context.Context, client agentClient, verdict review.Verdict, applied bool) error {
	if !validRecordID(verdict.ID) {
		return errors.New("invalid released review ID")
	}
	return client.send(ctx, "reviews/"+verdict.ID+"/applied", struct {
		Revision    string `json:"revision"`
		Applied     bool   `json:"applied"`
		ApplyMember string `json:"applyMember,omitempty"`
	}{verdict.Revision, applied, verdict.ApplyMember}, nil)
}
