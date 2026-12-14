# Spec Delta

## Purpose

Provide one browser Inbox for reviewing agent submissions and finding the decisions and feedback associated with each session.

## ADDED Requirements

### Requirement: One Inbox per agent host

ReviewHatch SHALL show one Inbox with submissions grouped by originating agent session.
New items SHALL appear in that window without opening another tab or replacing the review someone is already reading.

#### Scenario: Choose a session to review

- **WHEN** a reviewer opens the Inbox
- **THEN** the reviewer can choose an agent session on desktop or mobile
- **AND** the Inbox shows reviews for one session at a time, starting with a session awaiting a decision when none was selected

#### Scenario: An agent session ends

- **WHEN** ReviewHatch receives an authenticated session-end event
- **THEN** the Inbox hides the matching session once it has no reviews awaiting decisions
- **AND** its review history, feedback, and settings remain available if it submits another review

#### Scenario: Set review mode at session start

- **WHEN** ReviewHatch receives an authenticated session-start event for a new or resumed session
- **THEN** the session appears in the Inbox before its first review
- **AND** the reviewer can change its review mode from the session menu

#### Scenario: Identify a session's current work

- **WHEN** an authenticated agent sets or updates its session description
- **THEN** the Inbox shows the latest description for that session across its trusted directories
- **AND** the description is stored separately from the session's name and checklist

#### Scenario: Multiple agents submit changes

- **WHEN** two agent sessions submit changes while a review is open
- **THEN** their items appear under their respective sessions in the same Inbox
- **AND** the open review and its draft comments stay in place

#### Scenario: Reopen the Inbox

- **WHEN** a reviewer reloads the page or reconnects to the host
- **THEN** the Inbox shows persisted review items and their pending, resolved, and delivery states

### Requirement: Inline human review

ReviewHatch SHALL display a proposed edit as a revision-specific multi-file diff inside the Inbox.
The reviewer SHALL be able to attach comments to lines and ranges, add a general note, and submit the decision or feedback appropriate to that item's state.

#### Scenario: Review a blocking proposal

- **WHEN** the reviewer opens a held edit
- **THEN** the reviewer can approve with or without notes or request changes with anchored feedback
- **AND** the controls act on the exact revision displayed

#### Scenario: Review an applied change

- **WHEN** the reviewer opens an already released non-blocking edit
- **THEN** the reviewer can submit anchored feedback without changing the edit's recorded disposition

#### Scenario: Compare similar lines within a diff

- **WHEN** a removed line and an added line share enough text to compare reliably
- **THEN** the diff gives the changed portions stronger removal and addition backgrounds within their respective lines
- **AND** the reviewer can still use syntax highlighting, symbol inspection, and line comments

### Requirement: Non-blocking agent annotations

An agent SHALL be able to attach attributed line, range, or general annotations to a review revision and submit a Markdown artifact for asynchronous annotation.
Submitting an agent annotation or artifact SHALL return without waiting for human input.

#### Scenario: Agent supplies context and an artifact

- **WHEN** an agent adds annotations to a proposed diff and submits a Markdown artifact for feedback
- **THEN** both appear in the originating session's space with agent attribution
- **AND** neither action creates or resolves a blocking edit approval

### Requirement: Mobile and desktop feature parity

The same Inbox SHALL offer every review action and workflow in supported desktop and mobile browsers.
The UI SHALL adapt navigation, commenting, and decision controls to touch and keyboard use without requiring a desktop layout.

#### Scenario: Finish a review from a phone

- **WHEN** a reviewer opens a pending multi-file edit on a phone
- **THEN** the reviewer can switch files, navigate code, write and edit inline comments, and submit the same decision as on desktop

#### Scenario: Use the desktop Inbox

- **WHEN** a reviewer uses keyboard and mouse on desktop
- **THEN** the same session, annotation, navigation, and decision features are available with visible keyboard focus
