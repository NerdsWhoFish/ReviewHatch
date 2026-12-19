package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	urfavecli "github.com/urfave/cli/v3"
)

func waitClaudeFeedback(ctx context.Context, cfg config.Config, event agenthook.Event, output io.Writer) error {
	if event.Host != agenthook.Claude || (event.Name != agenthook.SessionStart && event.Name != agenthook.Stop) {
		return errors.New("rewake requires a Claude SessionStart or Stop hook")
	}
	root, err := trustedWorkingRoot(cfg, event.CWD)
	if err != nil {
		return nil
	}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(token))
	lock, err := os.OpenFile(filepath.Join(cfg.DataDir, "rewake-"+hex.EncodeToString(digest[:])), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	} else if err != nil {
		return err
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	if err := registerHook(ctx, client, event, root); err != nil {
		return err
	}
	pause := rewakeMinPause
	for ctx.Err() == nil {
		started := time.Now()
		poll, cancel := context.WithTimeout(ctx, rewakePollSeconds*time.Second+agentCallTimeout)
		var feedback review.Feedback
		err := client.held().send(poll, "feedback/claim", map[string]int{"waitSeconds": rewakePollSeconds}, &feedback)
		cancel()
		if err == nil {
			return emitRewake(ctx, client, output, feedback)
		}
		// Only a poll the broker actually held open proves the loop is not spinning.
		if errors.Is(err, agentStatus(http.StatusNotFound)) && time.Since(started) >= rewakeMinPoll {
			pause = rewakeMinPause
			continue
		}
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
		pause = min(2*pause, rewakeMaxPause)
	}
	return nil
}

const (
	rewakePollSeconds = 25
	rewakeMinPoll     = 5 * time.Second
	rewakeMinPause    = time.Second
	rewakeMaxPause    = time.Minute
)

func emitRewake(ctx context.Context, client agentClient, output io.Writer, feedback review.Feedback) error {
	if !validRecordID(feedback.ID) {
		return errors.New("invalid feedback delivery ID")
	}
	if _, err := fmt.Fprintln(output, feedback.Text); err != nil {
		return err
	}
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = client.send(ackCtx, "feedback/"+feedback.ID+"/ack", map[string]string{"state": "delivered"}, nil)
	return urfavecli.Exit("", 2)
}
