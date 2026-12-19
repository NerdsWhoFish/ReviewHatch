package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func (response *hookResponse) checkTurnLint(ctx context.Context, final bool) error {
	var result review.TurnLintResult
	request := struct {
		Final bool `json:"final"`
	}{Final: final}
	if err := response.client.held().send(ctx, "lint/turn", request, &result); err != nil {
		return brokerFailure("turn lint", err)
	}
	if !result.Blocked && (final || (result.Reason == "" && len(result.Findings) == 0)) {
		return nil
	}
	var feedback strings.Builder
	if final {
		feedback.WriteString("ReviewRabbit turn lint did not pass. Fix the findings before ending the turn.")
	} else {
		feedback.WriteString("ReviewRabbit lint found issues in this batch. Required findings must be fixed before the turn ends.")
	}
	if result.Reason != "" {
		fmt.Fprintf(&feedback, "\n\n%s", result.Reason)
	}
	for _, finding := range result.Findings {
		fmt.Fprintf(&feedback, "\n- %s:%d: %s (%s)", finding.Path, finding.Line, finding.Message, finding.Linter)
	}
	response.ContinueTurn, response.Feedback = result.Blocked, feedback.String()
	return nil
}
