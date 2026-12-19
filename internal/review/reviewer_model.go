package review

import "time"

const (
	reviewerQueued  = "queued"
	reviewerRunning = "running"
	reviewerSkipped = "skipped"
)

type ReviewerProfile struct {
	Name, Harness, Model, Effort, Prompt string
	Description                          string
	EnabledByDefault                     bool
	MaxTurns, TimeoutSeconds             int
}

type ReviewerTurn struct {
	SessionID, AssignmentID, Token, Root, Prompt string
	EvidencePath                                 string
	Profile                                      ReviewerProfile
}

type ReviewerOption struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Enabled     bool   `json:"enabled"`
}

type ReviewerResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Turns  int    `json:"turns,omitempty"`
}

type ReviewerVerdictInput struct {
	AssignmentID string `json:"assignmentId"`
	Decision     string `json:"decision"`
	Reason       string `json:"reason,omitempty"`
}

type reviewerSelection struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type reviewerPreferences struct {
	Enabled   map[string]bool `json:"enabled"`
	RuntimeID string          `json:"runtimeId"`
}

type reviewerBatch struct {
	QueuedAt     time.Time `json:"queuedAt"`
	ReadyAt      time.Time `json:"readyAt,omitzero"`
	RuntimeID    string    `json:"runtimeId"`
	TurnFindings []Finding `json:"turnFindings,omitempty"`
	AuthorNotes  []Comment `json:"authorNotes,omitempty"`
}

type reviewerBatchIndex struct {
	QueuedAt  time.Time        `json:"queuedAt"`
	ReadyAt   time.Time        `json:"readyAt,omitzero"`
	ReviewID  string           `json:"reviewId"`
	SessionID string           `json:"sessionId"`
	RuntimeID string           `json:"runtimeId"`
	Results   []ReviewerResult `json:"results"`
}

func (result ReviewerResult) pending() bool {
	return result.Status == reviewerQueued || result.Status == reviewerRunning
}
