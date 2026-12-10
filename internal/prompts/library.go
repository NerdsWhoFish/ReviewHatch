package prompts

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"text/template"
)

type Event string

const (
	ChangesRequested   Event = "request_changes"
	ReviewFeedback     Event = "feedback"
	ApprovedWithNotes  Event = "approve_with_notes"
	LintIssue          Event = "lint_issue"
	OperationalMessage Event = "operational"
	Wake               Event = "wake"

	maxTemplateSize = 64 << 10
	maxPromptSize   = 512 << 10
)

type Comment struct {
	Path    string
	Side    string
	Line    int
	EndLine int
	Text    string
}

type Finding struct {
	Linter   string
	File     string
	Line     int
	Column   int
	Rule     string
	Severity string
	Message  string
}

type Variables struct {
	SessionID  string
	ReviewID   string
	Revision   string
	DeliveryID string
	Comments   []Comment
	Findings   []Finding
	Message    string
	Feedback   string
}

type identifiers struct {
	SessionID  string
	ReviewID   string
	Revision   string
	DeliveryID string
}

type reviewVariables struct {
	identifiers
	Comments []Comment
	Message  string
}

type lintVariables struct {
	identifiers
	Findings []Finding
	Message  string
}

type operationalVariables struct {
	identifiers
	Message string
}

type wakeVariables struct {
	DeliveryID string
	Feedback   string
}

type Library struct {
	Dir string
}

//go:embed defaults/*.md
var defaults embed.FS

func (library Library) Seed() error {
	if err := os.MkdirAll(library.Dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(library.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := defaults.ReadDir("defaults")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		body, err := defaults.ReadFile("defaults/" + name)
		if err != nil {
			return err
		}
		if err := writeDefault(root, name, body); err != nil {
			return fmt.Errorf("seed prompt %s: %w", name, err)
		}
	}
	return nil
}

func writeDefault(root *os.Root, name string, body []byte) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.Write(body)
	if err := errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, root.Remove(name))
	}
	return nil
}

func (library Library) Render(event Event, vars Variables) (string, error) {
	name, input := prompt(event, vars)
	if name == "" {
		return "", errors.New("unknown prompt event")
	}
	if event == Wake && strings.TrimSpace(vars.DeliveryID) == "" {
		return "", promptError(event, name, "delivery ID is required")
	}
	root, err := os.OpenRoot(library.Dir)
	if err != nil {
		return "", promptError(event, name, "could not open the prompt directory")
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTemplateSize {
		return "", promptError(event, name, "expected a readable Markdown file within the template size limit")
	}
	file, err := root.Open(name)
	if err != nil {
		return "", promptError(event, name, "could not open the template")
	}
	defer func() { _ = file.Close() }()
	source, err := io.ReadAll(io.LimitReader(file, maxTemplateSize+1))
	if err != nil || len(source) > maxTemplateSize {
		return "", promptError(event, name, "could not read the template within the size limit")
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(string(source))
	if err != nil {
		return "", promptError(event, name, "invalid template syntax")
	}
	var output promptBuffer
	if err := tmpl.Execute(&output, input); err != nil {
		return "", promptError(event, name, "invalid variable or prompt output")
	}
	rendered := strings.TrimSpace(output.buffer.String())
	if rendered == "" {
		return "", promptError(event, name, "prompt is empty")
	}
	if event == Wake && vars.Feedback != "" && !strings.Contains(rendered, vars.Feedback) {
		return "", promptError(event, name, "wake template must include the rendered feedback")
	}
	return rendered, nil
}

func prompt(event Event, vars Variables) (string, any) {
	ids := identifiers{SessionID: vars.SessionID, ReviewID: vars.ReviewID, Revision: vars.Revision, DeliveryID: vars.DeliveryID}
	review := reviewVariables{identifiers: ids, Comments: vars.Comments, Message: vars.Message}
	switch event {
	case ChangesRequested:
		return "request-changes.md", review
	case ReviewFeedback:
		return "review-feedback.md", review
	case ApprovedWithNotes:
		return "approve-with-notes.md", review
	case LintIssue:
		return "linter-issue.md", lintVariables{identifiers: ids, Findings: vars.Findings, Message: vars.Message}
	case OperationalMessage:
		return "operational-message.md", operationalVariables{identifiers: ids, Message: vars.Message}
	case Wake:
		return "wake.md", wakeVariables{DeliveryID: vars.DeliveryID, Feedback: vars.Feedback}
	default:
		return "", nil
	}
}

func promptError(event Event, name, message string) error {
	return fmt.Errorf("prompt %s (%s): %s", event, name, message)
}

type promptBuffer struct {
	buffer bytes.Buffer
}

func (buffer *promptBuffer) Write(data []byte) (int, error) {
	if len(data) > maxPromptSize-buffer.buffer.Len() {
		return 0, errors.New("prompt exceeds output limit")
	}
	return buffer.buffer.Write(data)
}
