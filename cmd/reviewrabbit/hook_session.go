package main

import (
	"bytes"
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

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

// Claude records a session's generated title only in its transcript and
// re-appends it as the transcript grows, so the tail holds the latest one.
const transcriptTitleWindow = 1 << 20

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
	if event.Host != agenthook.Claude {
		return nil
	}
	var title *string
	switch event.Name {
	case agenthook.SessionStart, agenthook.UserPromptSubmit:
		// Claude sends session_title only for a name the user chose.
		if len(event.SessionTitle) > 0 && json.Unmarshal(event.SessionTitle, &title) != nil {
			return nil
		}
		if title == nil {
			title = transcriptTitle(event.TranscriptPath, event.SessionID)
		}
	case agenthook.Stop:
		title = transcriptTitle(event.TranscriptPath, event.SessionID)
	}
	if title == nil {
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

// transcriptTitle prefers a user's rename over the generated title.
func transcriptTitle(path, session string) *string {
	if !filepath.IsAbs(path) {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	offset := max(0, info.Size()-transcriptTitleWindow)
	data := make([]byte, info.Size()-offset)
	if _, err := file.ReadAt(data, offset); err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	var custom, generated *string
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`-title"`)) {
			continue
		}
		var record struct {
			Type        string `json:"type"`
			SessionID   string `json:"sessionId"`
			CustomTitle string `json:"customTitle"`
			AITitle     string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &record) != nil || (record.SessionID != "" && record.SessionID != session) {
			continue
		}
		switch record.Type {
		case "custom-title":
			custom = &record.CustomTitle
		case "ai-title":
			generated = &record.AITitle
		}
	}
	if custom != nil && *custom != "" {
		return custom
	}
	return generated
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
