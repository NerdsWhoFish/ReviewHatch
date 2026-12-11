package review

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

const maxTaskSessions = 128

type Task struct {
	Step   string `json:"step"`
	Status string `json:"status"`
}

type TaskUpdate struct {
	ToolUseID string `json:"toolUseId"`
	Tasks     []Task `json:"tasks"`
}

type taskSnapshot struct {
	toolUseID string
	tasks     []Task
	updatedAt time.Time
}

type taskSnapshots struct {
	mu        sync.Mutex
	bySession map[string]taskSnapshot
}

func (q *taskSnapshots) forInbox() map[string][]Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	result := make(map[string][]Task, len(q.bySession))
	for id, snapshot := range q.bySession {
		result[id] = slices.Clone(snapshot.tasks)
	}
	return result
}

func (q *taskSnapshots) replace(sessionID string, snapshot taskSnapshot) {
	if _, exists := q.bySession[sessionID]; !exists && len(q.bySession) >= maxTaskSessions {
		var oldestID string
		var oldest time.Time
		for id, stored := range q.bySession {
			if oldestID == "" || stored.updatedAt.Before(oldest) {
				oldestID, oldest = id, stored.updatedAt
			}
		}
		delete(q.bySession, oldestID)
	}
	q.bySession[sessionID] = snapshot
}

func (s *Service) updateTasksRequest(w http.ResponseWriter, r *http.Request, session Session) {
	if session.Agent != "codex" || !s.sessionAuthorized(session) {
		reply(w, nil, ErrForbidden)
		return
	}
	var input TaskUpdate
	r.Body = http.MaxBytesReader(w, r.Body, 24<<10)
	if decode(w, r, &input) {
		reply(w, nil, s.updateTasks(r.Context(), session, input))
	}
}

func (s *Service) updateTasks(ctx context.Context, session Session, input TaskUpdate) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.tasks.update")
	defer span.End()
	if !validLabel(input.ToolUseID, 180) || !validTasks(input.Tasks) {
		recordChangeOutcome(span, false, ErrInvalid)
		return ErrInvalid
	}
	changed, err := s.replaceTasks(ctx, session, input)
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func (s *Service) replaceTasks(ctx context.Context, session Session, input TaskUpdate) (bool, error) {
	s.tasks.mu.Lock()
	defer s.tasks.mu.Unlock()
	var key string
	var previous taskSnapshot
	reopened := false
	if err := s.write(ctx, func(tx *bolt.Tx) error {
		current, err := get[Session](tx, sessions, session.ID)
		if err != nil {
			return err
		}
		if current.Credential != session.Credential {
			return ErrForbidden
		}
		key = s.sessionThreadKey(current)
		previous = s.tasks.bySession[key]
		if previous.toolUseID == input.ToolUseID || len(input.Tasks) == 0 || !current.Hidden {
			return nil
		}
		current.Hidden, reopened = false, true
		return put(tx, sessions, current.ID, current)
	}); err != nil {
		return false, err
	}
	if previous.toolUseID == input.ToolUseID {
		return false, nil
	}
	if len(input.Tasks) == 0 {
		delete(s.tasks.bySession, key)
		return len(previous.tasks) > 0, nil
	}
	s.tasks.replace(key, taskSnapshot{
		toolUseID: input.ToolUseID, tasks: slices.Clone(input.Tasks), updatedAt: time.Now(),
	})
	return reopened || !slices.Equal(previous.tasks, input.Tasks), nil
}

func validTasks(tasks []Task) bool {
	if tasks == nil || len(tasks) > 32 {
		return false
	}
	for _, task := range tasks {
		if !validLabel(task.Step, 512) || !utf8.ValidString(task.Step) || strings.TrimSpace(task.Step) == "" {
			return false
		}
		switch task.Status {
		case "pending", "inProgress", "completed":
		default:
			return false
		}
	}
	return true
}
