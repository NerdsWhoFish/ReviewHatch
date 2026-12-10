package review

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNativeTasksReplaceTheOriginatingInboxSnapshot(t *testing.T) {
	trusted, untrusted := strings.Repeat("a", 32), strings.Repeat("b", 32)
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		AuthenticateNativeCodex: func(session Session) bool {
			return session.Credential == tokenDigest(trusted)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	root := t.TempDir()
	session, err := s.Register(trusted, Registration{Agent: "codex", Name: "Task agent", NativeID: "native-thread", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(untrusted, Registration{Agent: "codex", Name: "Adapter", NativeID: "adapter-thread", Root: root}); err != nil {
		t.Fatal(err)
	}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 0 {
		t.Fatalf("idle registrations became visible: %+v, %v", inbox, err)
	}
	post := func(credential, input string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/tasks", strings.NewReader(input))
		req.Header.Set("Authorization", "Bearer "+credential)
		out := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(out, req)
		return out.Code
	}
	first := `{"toolUseId":"task-tool-1","tasks":[{"step":"Fixture private task","status":"inProgress"},{"step":"Exercise the update","status":"pending"}]}`
	if status := post(untrusted, first); status != http.StatusForbidden {
		t.Fatalf("adapter task update: status %d", status)
	}
	if status := post(trusted, `{"toolUseId":"invalid","tasks":null}`); status != http.StatusBadRequest {
		t.Fatalf("malformed task update: status %d", status)
	}
	changed := s.Changed()
	if status := post(trusted, first); status != http.StatusOK {
		t.Fatalf("native task update: status %d", status)
	}
	select {
	case <-changed:
	default:
		t.Fatal("task update did not notify Inbox subscribers")
	}
	initial := []Task{{Step: "Fixture private task", Status: "inProgress"}, {Step: "Exercise the update", Status: "pending"}}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 1 || inbox.Sessions[0].ID != session.ID || !slices.Equal(inbox.Sessions[0].Tasks, initial) {
		t.Fatalf("initial task snapshot = %+v, %v", inbox, err)
	}
	if err := s.CloseSession(t.Context(), session.ID); err != nil {
		t.Fatal(err)
	}
	if status := post(trusted, first); status != http.StatusOK {
		t.Fatalf("repeat task event: status %d", status)
	}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 1 || !inbox.Sessions[0].Hidden || len(inbox.Sessions[0].Tasks) != 0 {
		t.Fatalf("repeat task event reopened a closed session: %+v, %v", inbox, err)
	}
	next := `{"toolUseId":"task-tool-2","tasks":[{"step":"Exercise the update","status":"completed"}]}`
	if status := post(trusted, next); status != http.StatusOK {
		t.Fatalf("replacement task update: status %d", status)
	}
	latest := []Task{{Step: "Exercise the update", Status: "completed"}}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 1 || inbox.Sessions[0].Hidden || !slices.Equal(inbox.Sessions[0].Tasks, latest) {
		t.Fatalf("task update did not replace and reopen: %+v, %v", inbox, err)
	}
	if status := post(trusted, `{"toolUseId":"task-tool-3","tasks":[]}`); status != http.StatusOK {
		t.Fatalf("empty task update: status %d", status)
	}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 0 {
		t.Fatalf("cleared task list remained visible: %+v, %v", inbox, err)
	}
	data, err := os.ReadFile(s.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("Fixture private task")) || bytes.Contains(data, []byte("Exercise the update")) {
		t.Fatal("native task text reached the persistent store")
	}
}
