package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/NerdsWhoFish/ReviewHatch/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewHatch/internal/config"
	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
)

func registerHook(ctx context.Context, client agentClient, event agenthook.Event, root string) error {
	kind := string(event.Host)
	capabilities := []string{"edit", "annotations", "active_feedback"}
	if event.Host == agenthook.Codex {
		capabilities = append(capabilities, "wake")
	} else {
		capabilities = append(capabilities, "async_rewake")
	}
	id := []rune(event.SessionID)
	name := kind + " " + string(id[max(0, len(id)-8):])
	return client.send(ctx, "sessions", review.Registration{Agent: kind, Name: name,
		Root: root, NativeID: event.SessionID, Capabilities: capabilities, NativeTitle: claudeTitle(event)}, nil)
}

func claudeTitle(event agenthook.Event) *string {
	if event.Host != agenthook.Claude || (event.Name != agenthook.SessionStart && event.Name != agenthook.UserPromptSubmit) {
		return nil
	}
	var title *string
	if json.Unmarshal(event.SessionTitle, &title) != nil || title == nil {
		return nil
	}
	if *title == "" {
		return title
	}
	name, err := review.NormalizeSessionName(*title)
	if err != nil {
		return nil
	}
	return &name
}

func trustedWorkingRoot(cfg config.Config, cwd string) (string, error) {
	return cfg.WorkingRoot(cwd)
}

func sessionToken(cfg config.Config, event agenthook.Event, root string) (string, error) {
	if len(event.SessionID) > 180 || strings.ContainsAny(event.SessionID, "\x00\r\n") {
		return "", errors.New("invalid native session ID")
	}
	path := filepath.Join(cfg.DataDir, "native-key")
	key, err := readPrivate(path, 32)
	if errors.Is(err, os.ErrNotExist) {
		generated := make([]byte, 32)
		rand.Read(generated)
		if err := writePrivateOnce(cfg.DataDir, "native-key", generated); err != nil {
			return "", err
		}
		key, err = readPrivate(path, 32)
	}
	if err != nil || len(key) != 32 {
		return "", errors.New("could not read the private native integration key")
	}
	return signSessionToken(key, event, root), nil
}

func signSessionToken(key []byte, event agenthook.Event, root string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, string(event.Host)+"\x00"+root+"\x00"+event.SessionID)
	return hex.EncodeToString(mac.Sum(nil))
}

func writePrivateOnce(directory, name string, data []byte) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("integration data directory must be private")
	}
	file, err := os.CreateTemp(directory, ".new-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(data)
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Link(file.Name(), filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func readPrivate(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, errors.New("invalid private integration file")
	}
	return os.ReadFile(path)
}
