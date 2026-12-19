# Lint non-blocking edits at turn boundaries

- **Status** Accepted
- **Date** 2026-12-18

## Context and problem statement

Project linters can reject the first half of a coordinated refactor because the companion edit has yet to run. Retrying one tool call at a time can make an otherwise valid cross-file change impossible. The blocking review workflow still needs a checked proposal before it asks for approval.

## Considered options

- Check each proposal in isolation. Each release has a lint verdict, but other calls in the same model response cannot contribute to that verdict.
- Filter out all findings on lines outside the edit. This hides some genuine regressions in callers and generated files and can still leave an uncompilable workspace between approved edits.
- Let non-blocking native hooks defer required lint to turn end only when the operator opts in with a hook flag. Installations that keep the old hook commands never get the fix.
- Defer required lint to turn end for every non-blocking native session. Use complete tool batches for mid-turn feedback when the host exposes them.

## Decision outcome

~~Keep required per-proposal checks for blocking reviews and custom adapters. Native Codex and Claude Code hooks always request turn lint, and the broker defers only edits from non-blocking native sessions.~~ [Superseded by ADR 0013](0013-run-checks-before-native-writes.md#decision-outcome) A non-blocking edit still needs a valid preview, a frozen snapshot, and a matching live baseline before release.

The broker records released paths and outstanding writes together before authorizing the tool to run. Claude Code's PostToolBatch hook can lint the live result of a batch and return findings as guidance. Stop checks the latest contents of the accumulated targets, including deletions, using the configured sandboxed project profiles. It asks the host to continue the turn when a required check fails. The ledger clears only after the checked targets still match the recorded release and application state. Interrupted turns leave their pending targets for the next Stop.

## Consequences

- ~~A coordinated non-blocking refactor can pass through a temporarily inconsistent state, with required checks at the end of the turn.~~ [Superseded by ADR 0013](0013-run-checks-before-native-writes.md#decision-outcome)
- Codex can submit a multi-file change in one `apply_patch`. ~~Its Stop hook checks the accumulated result across multiple tool calls.~~ [Superseded by ADR 0013](0013-run-checks-before-native-writes.md#decision-outcome)
- The host can interrupt a turn or impose a limit on Stop continuations. Pending targets stay in the broker and are checked on a later Stop.
- In-flight writes delay the audit briefly. After the handoff timeout, lint checks the live files and a late apply report queues a fresh check.
- Custom integrations continue to use per-proposal lint.
- A Stop hook that cannot reach the broker or runs outside a trusted directory lets the turn end. Holding every turn open on a broker outage would trap agents, so the pending targets wait for the next Stop instead.
- The Stop hook needs a host timeout long enough for project checks. A short timeout ends the check silently and defers it to the next Stop.
