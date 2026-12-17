package agenthook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"unicode/utf8"
)

type Host string

const (
	Codex  Host = "codex"
	Claude Host = "claude"

	SessionStart       = "SessionStart"
	SessionEnd         = "SessionEnd"
	UserPromptSubmit   = "UserPromptSubmit"
	PreToolUse         = "PreToolUse"
	PostToolUse        = "PostToolUse"
	PostToolUseFailure = "PostToolUseFailure"
	PostToolBatch      = "PostToolBatch"
	Stop               = "Stop"
	Interrupt          = "Interrupt"

	maxEventBytes = 16 << 20
)

type Event struct {
	TurnLint       bool            `json:"-"`
	Host           Host            `json:"-"`
	Name           string          `json:"hook_event_name"`
	SessionID      string          `json:"session_id"`
	Source         string          `json:"source"`
	SessionTitle   json.RawMessage `json:"session_title"`
	AgentID        json.RawMessage `json:"agent_id"`
	AgentType      json.RawMessage `json:"agent_type"`
	TurnID         string          `json:"turn_id"`
	ToolUseID      string          `json:"tool_use_id"`
	CWD            string          `json:"cwd"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	StopHookActive bool            `json:"stop_hook_active"`
	ToolCalls      []struct {
		ToolName string `json:"tool_name"`
	} `json:"tool_calls"`
}

func Decode(host Host, input io.Reader) (Event, error) {
	if host != Codex && host != Claude {
		return Event{}, errors.New("unsupported agent hook host")
	}
	data, err := io.ReadAll(io.LimitReader(input, maxEventBytes+1))
	if err != nil || len(data) > maxEventBytes || !utf8.Valid(data) {
		return Event{}, errors.New("could not read native hook input within the size or encoding limit")
	}
	event := Event{Host: host}
	if json.Unmarshal(data, &event) != nil {
		return Event{}, errors.New("invalid native hook JSON")
	}
	if event.Name == "" || event.SessionID == "" || !filepath.IsAbs(event.CWD) {
		return Event{}, errors.New("native hook input needs an event, session ID, and absolute working directory")
	}
	return event, nil
}

func (event Event) IsEdit() bool {
	switch event.Name {
	case PreToolUse, PostToolUse, PostToolUseFailure:
	default:
		return false
	}
	switch event.Host {
	case Codex:
		return event.ToolName == "apply_patch"
	case Claude:
		return event.ToolName == "Edit" || event.ToolName == "Write" || event.ToolName == "MultiEdit" || event.ToolName == "NotebookEdit"
	default:
		return false
	}
}

func (event Event) IsNativeQuestion() bool {
	return event.Host == Codex && event.Name == PreToolUse &&
		(event.ToolName == "request_user_input" || event.ToolName == "request_user_input_async")
}

func (event Event) IsNativeTaskUpdate() bool {
	return event.Host == Codex && event.Name == PostToolUse && event.ToolName == "update_plan"
}

func (event Event) IsClaudeQuestion() bool {
	return event.Host == Claude && event.Name == PreToolUse && event.ToolName == "AskUserQuestion"
}

func (event Event) ChecksTurnLint() bool {
	if !event.TurnLint {
		return false
	}
	if event.Name == Stop {
		return true
	}
	if event.Host == Claude && event.Name == PostToolBatch {
		for _, call := range event.ToolCalls {
			tool := Event{Host: Claude, Name: PostToolUse, ToolName: call.ToolName}
			if tool.IsEdit() {
				return true
			}
		}
	}
	return false
}

// EditKey stays stable between the pre- and post-tool hooks.
func (event Event) EditKey() string {
	if !event.IsEdit() || event.SessionID == "" || event.ToolUseID == "" {
		return ""
	}
	identity, _ := json.Marshal([]string{string(event.Host), event.SessionID, event.TurnID, event.ToolUseID})
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:])
}

// InputDigest identifies what an edit writes, ignoring JSON layout and fields
// the preview does not read, so pre- and post-tool inputs compare reliably.
func (event Event) InputDigest() string {
	if !event.IsEdit() {
		return ""
	}
	var input struct {
		Command *string             `json:"command,omitempty"`
		Path    *string             `json:"file_path,omitempty"`
		Content *string             `json:"content,omitempty"`
		Old     *string             `json:"old_string,omitempty"`
		New     *string             `json:"new_string,omitempty"`
		All     *bool               `json:"replace_all,omitempty"`
		Edits   []claudeReplacement `json:"edits,omitempty"`
	}
	if json.Unmarshal(event.ToolInput, &input) != nil {
		return ""
	}
	if input.Command != nil {
		canonical := canonicalPatch(*input.Command)
		input.Command = &canonical
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func (event Event) PatchNoteKey(scope string, files []File) string {
	if event.Host != Codex || event.Name != PreToolUse || !event.IsEdit() {
		return ""
	}
	patch, err := event.patchCommand()
	if err != nil {
		return ""
	}
	identity := struct {
		Patch string
		Scope string
		Files []File
	}{Patch: canonicalPatch(patch), Scope: scope, Files: files}
	hash := sha256.New()
	_ = json.NewEncoder(hash).Encode(identity)
	return hex.EncodeToString(hash.Sum(nil))
}

// CanDeliver reports whether Respond can add context at this hook boundary.
func (event Event) CanDeliver() bool {
	switch event.Name {
	case PreToolUse, PostToolUse, SessionStart, UserPromptSubmit:
		return true
	case PostToolUseFailure:
		return event.Host == Claude
	case PostToolBatch:
		return event.Host == Claude
	case Stop:
		return !event.StopHookActive
	default:
		return false
	}
}

type Response struct {
	Deny                bool
	ContinueTurn        bool
	Feedback            string
	ClaudeQuestionInput json.RawMessage
}

type hookOutput struct {
	Specific *specificOutput `json:"hookSpecificOutput,omitempty"`
	Decision string          `json:"decision,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

type specificOutput struct {
	EventName                string          `json:"hookEventName"`
	PermissionDecision       string          `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string          `json:"permissionDecisionReason,omitempty"`
	AdditionalContext        string          `json:"additionalContext,omitempty"`
	UpdatedInput             json.RawMessage `json:"updatedInput,omitempty"`
}

func Respond(w io.Writer, event Event, response Response) error {
	output := hookOutput{}
	switch {
	case response.ContinueTurn:
		if event.Name != Stop || response.Feedback == "" {
			return errors.New("continuing a turn requires Stop hook feedback")
		}
		output.Decision, output.Reason = "block", response.Feedback
	case response.Deny:
		if event.Name != PreToolUse {
			return errors.New("only a pre-tool hook can deny a tool call")
		}
		output.Specific = &specificOutput{
			EventName: event.Name, PermissionDecision: "deny", PermissionDecisionReason: response.Feedback,
		}
	case len(response.ClaudeQuestionInput) != 0:
		if !event.IsClaudeQuestion() {
			return errors.New("only a Claude question hook can return revised question input")
		}
		output.Specific = &specificOutput{
			EventName: event.Name, PermissionDecision: "allow", UpdatedInput: response.ClaudeQuestionInput,
		}
	case response.Feedback == "":
	case !event.CanDeliver():
		return errors.New("native hook does not accept feedback at this boundary")
	case event.Name == Stop:
		output.Decision, output.Reason = "block", response.Feedback
	default:
		// A permission override would bypass host approvals or require updatedInput.
		output.Specific = &specificOutput{EventName: event.Name, AdditionalContext: response.Feedback}
	}
	return json.NewEncoder(w).Encode(output)
}
