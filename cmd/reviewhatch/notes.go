package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NerdsWhoFish/ReviewHatch/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewHatch/internal/cli"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
	urfavecli "github.com/urfave/cli/v3"
)

func agentNoteCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "note", Usage: "Queue an agent note for an exact Codex patch", ArgsUsage: "[FILE] NOTE",
		Flags: append(agentIdentityFlags(),
			&urfavecli.StringFlag{Name: "patch-file", Value: "-", Usage: "Path to the native apply_patch input, or - to read it from stdin"},
			&urfavecli.StringFlag{Name: "line", Usage: "File line or inclusive range (for example, 42-44)"},
			&urfavecli.StringFlag{Name: "side", Usage: "Diff side, new (default) or old"},
		),
		Action: queueAgentNote,
	}
}

func queueAgentNote(ctx context.Context, cmd *urfavecli.Command) error {
	if host := cmd.String("host"); host != "" && host != string(agenthook.Codex) {
		return errors.New("queued patch notes require a Codex session")
	}
	note, err := parseAgentNote(cmd.Args().Slice(), cmd.String("line"), cmd.String("side"))
	if err != nil {
		return err
	}
	patch, err := readNotePatch(cmd.Root().Reader, cmd.String("patch-file"))
	if err != nil {
		return err
	}
	cfg, err := cli.LoadConfig(cmd)
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := trustedWorkingRoot(cfg, cwd)
	if err != nil {
		return err
	}
	input, _ := json.Marshal(map[string]string{"command": patch})
	event := agenthook.Event{Host: agenthook.Codex, Name: agenthook.PreToolUse, ToolName: "apply_patch", CWD: cwd, ToolInput: input}
	prepared, err := prepareHookFiles(cfg, event, root)
	if err != nil {
		return fmt.Errorf("preview patch for queued note: %w", err)
	}
	preview := review.Review{Summary: review.Summary{Kind: "edit"}, Files: make([]review.File, 0, len(prepared.files))}
	for _, file := range prepared.files {
		preview.Files = append(preview.Files, review.File(file))
	}
	if note.Path != "" && !review.ValidComment(preview, note) {
		targetRoot, err := reviewScopeRoot(root, prepared.scope)
		if err != nil {
			return err
		}
		target := note.Path
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
		relative, err := filepath.Rel(targetRoot, target)
		if err == nil {
			note.Path = filepath.ToSlash(relative)
		}
	}
	if !review.ValidComment(preview, note) {
		return errors.New("note needs text and a valid line range on the selected side of a file in this patch")
	}
	token, err := requestToken(ctx, cfg, cmd)
	if err != nil {
		return err
	}
	queued := review.QueuedNote{PatchKey: event.PatchNoteKey(prepared.scope, prepared.files), Comment: note}
	if err := newAgentClient(cfg.Agent.Socket, token).send(ctx, "notes", queued, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.Root().Writer, "Queued note for the matching patch.")
	return err
}

func parseAgentNote(args []string, line, side string) (review.Comment, error) {
	if len(args) == 1 && line == "" && side == "" {
		return review.Comment{Body: args[0]}, nil
	}
	if len(args) != 2 || line == "" {
		return review.Comment{}, errors.New("provide a note, or a file and note with --line")
	}
	if side == "" {
		side = "new"
	}
	if side != "new" && side != "old" {
		return review.Comment{}, errors.New("--side must be new or old")
	}
	first, last, hasRange := strings.Cut(line, "-")
	start, err := strconv.Atoi(first)
	if err != nil || start < 1 {
		return review.Comment{}, errors.New("--line needs a positive line number or inclusive range")
	}
	note := review.Comment{Path: filepath.ToSlash(args[0]), Side: side, Line: start, Body: args[1]}
	if hasRange {
		note.EndLine, err = strconv.Atoi(last)
		if err != nil || note.EndLine < start {
			return review.Comment{}, errors.New("--line needs a positive line number or inclusive range")
		}
	}
	return note, nil
}

func readNotePatch(input io.Reader, path string) (string, error) {
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer func() { _ = file.Close() }()
		input = file
	}
	patch, err := io.ReadAll(io.LimitReader(input, maxAgentJSON+1))
	if err != nil {
		return "", err
	}
	if len(patch) == 0 || len(patch) > maxAgentJSON {
		return "", errors.New("expected bounded apply_patch input")
	}
	return string(patch), nil
}
