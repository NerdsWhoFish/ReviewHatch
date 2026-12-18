package reviewtools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// InputOmission says why a discovered project file was left out of a snapshot.
type InputOmission string

const (
	OmittedLinked     InputOmission = "linked"
	OmittedOversized  InputOmission = "oversized"
	OmittedUnreadable InputOmission = "unreadable"
)

// The record holds one reason per line.
const omittedInputsFile = "omitted-inputs"

// OmittedInputs lists the distinct reasons discovered files were left out.
func (s *Snapshot) OmittedInputs() ([]InputOmission, error) {
	data, err := os.ReadFile(filepath.Join(s.directory, omittedInputsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var reasons []InputOmission
	for _, field := range strings.Fields(string(data)) {
		reason := InputOmission(field)
		if reason != OmittedLinked && reason != OmittedOversized && reason != OmittedUnreadable {
			return nil, errors.New("snapshot omission record is invalid")
		}
		reasons = append(reasons, reason)
	}
	return reasons, nil
}

func (s *Snapshot) requireLintInputs(profile LintProfile) error {
	reasons, err := s.OmittedInputs()
	if err != nil {
		return err
	}
	// A profile with explicit context files can distinguish required
	// configuration from oversized assets. Capture already rejects oversized
	// files matched by the profile or declared as context.
	if len(profile.ContextFiles) > 0 {
		reasons = slices.DeleteFunc(reasons, func(reason InputOmission) bool { return reason == OmittedOversized })
	}
	if len(reasons) == 0 {
		return nil
	}
	return &incompleteInputsError{check: profile.Name, reasons: reasons}
}

type incompleteInputsError struct {
	check   string
	reasons []InputOmission
}

func (e *incompleteInputsError) Error() string {
	return "project snapshot omitted inputs"
}

func (e *incompleteInputsError) CheckFailureKind() string {
	return "incomplete_snapshot"
}

func (e *incompleteInputsError) CheckMessage() string {
	causes := make([]string, 0, len(e.reasons))
	remedy := "Replace links with regular files, ignore unneeded files in Git, or narrow the check's root markers."
	for _, reason := range e.reasons {
		switch reason {
		case OmittedLinked:
			causes = append(causes, "symbolic or hard links")
		case OmittedOversized:
			causes = append(causes, "files over the snapshot limits")
			remedy = "Declare the check's required inputs in contextFiles, ignore unneeded files in Git, " +
				"replace links with regular files, or narrow the check's root markers."
		default:
			causes = append(causes, "files it could not read")
		}
	}
	return fmt.Sprintf("Required check %s cannot run on a partial project. The snapshot left out %s. %s",
		e.check, strings.Join(causes, " and "), remedy)
}
