# Spec Delta

## Purpose

Decide which proposed agent edits can proceed and return review feedback to the agent session that submitted them.

## ADDED Requirements

### Requirement: Shared agent integration contract

ReviewHatch SHALL publish one versioned contract for registering a session, submitting edits, and receiving correlated decisions and feedback.
Each documented integration SHALL declare which write operations it intercepts and how it delivers feedback to an active or idle session.

#### Scenario: Integrate a new agent host

- **WHEN** an operator wires a host's edit hooks and feedback delivery to the contract
- **THEN** that agent can use the same Inbox and wait for the same decisions as other integrations
- **AND** unsupported operations and delivery states are visible during setup

### Requirement: Blocking review by default

By default, ReviewHatch SHALL hold each integrated edit before it is applied until enabled lint checks pass and a human approves.
The effective mode SHALL be recorded with each request.

#### Scenario: Approve a held edit

- **WHEN** an agent submits an edit that passes lint in a session using the default mode
- **THEN** the edit awaits human review before it can proceed
- **AND** approval releases only that reviewed revision

#### Scenario: Request changes to a held edit

- **WHEN** a human requests changes on a pending edit
- **THEN** the submitted edit remains unapplied and the session receives the rendered review feedback
- **AND** a subsequent revision enters the review process separately

#### Scenario: Review ends without an approval

- **WHEN** the request expires, is cancelled, loses its live waiter, or can no longer match the proposed workspace baseline
- **THEN** the edit is not released and the Inbox shows why a fresh request is required

### Requirement: Non-blocking human review

ReviewHatch SHALL let an operator select non-blocking mode for a session.
It SHALL allow an edit that passes lint without waiting for a human and retain its reviewed revision for later feedback.

#### Scenario: Set the mode before the first edit

- **WHEN** a native agent sets its session's review mode from the CLI before submitting an edit
- **THEN** ReviewHatch registers the session as needed and persists the chosen mode for that thread
- **AND** the first edit uses that mode and runs required lint checks

#### Scenario: Change the mode with a review already open

- **WHEN** an authenticated agent changes its session's review mode
- **THEN** the Inbox reflects the new mode and later submissions use it
- **AND** existing reviews keep their recorded mode

#### Scenario: Review a released edit

- **WHEN** a non-blocking edit passes lint and the reviewer leaves feedback later
- **THEN** the edit can proceed once lint passes and the feedback goes to the original session
- **AND** the later feedback does not undo the applied edit or authorize a new write

#### Scenario: Lint rejects a non-blocking edit

- **WHEN** a non-blocking edit violates an enabled linter rule
- **THEN** the edit is denied before it is written and the lint feedback is queued to the agent

### Requirement: Automatic feedback delivery

ReviewHatch SHALL durably route each human or lint feedback submission to the originating session and track delivery.
For a connected integration it SHALL deliver without a user message, including waking an idle session where needed.

#### Scenario: Agent is working or idle

- **WHEN** human or lint feedback becomes available for a connected session
- **THEN** the session receives the rendered feedback through its integration, in either review mode
- **AND** the Inbox reports delivery based on the integration's acknowledgement

#### Scenario: Connection drops before delivery

- **WHEN** the original session temporarily disconnects before acknowledging feedback
- **THEN** feedback stays pending and is automatically delivered when that session reconnects or is resumed by its integration
- **AND** repeats of an acknowledged submission do not cause another delivery

#### Scenario: Session cannot be reached permanently

- **WHEN** the originating session is removed or cannot be resumed
- **THEN** the Inbox reports the delivery failure alongside the preserved feedback
- **AND** the system does not route the feedback to a different session
