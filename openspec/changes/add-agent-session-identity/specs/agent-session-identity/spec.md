# Spec Delta

## Purpose

Help reviewers recognize which agent session owns a review in a busy Inbox. Provider marks and display names make sessions readable while stable session identities keep their work associated correctly.

## ADDED Requirements

### Requirement: Recognizable provider mark

ReviewHatch SHALL show an approved, locally bundled logo beside each Inbox sidebar session whose provider has a known logo. Other sessions SHALL use a generic mark. The sidebar SHALL provide a textual equivalent for the provider.

#### Scenario: Recognized and unknown providers are shown together

- **WHEN** Codex, Claude Code, and an unrecognized integration appear in the Inbox
- **THEN** Codex and Claude Code use their corresponding logo when an approved asset is available
- **AND** the unrecognized integration uses the generic mark
- **AND** none of the marks requires a network request to a third party

### Requirement: Session display name precedence

ReviewHatch SHALL resolve each session display name from the agent's explicit name, then the native session title, then the existing session label. The same resolved name SHALL appear in the sidebar, mobile session picker, queue, and review view.

#### Scenario: Native session is already named

- **WHEN** an integrated host reports the current native title for a session with no explicit name
- **THEN** the Inbox displays that title for the existing session

#### Scenario: Metadata is unavailable

- **WHEN** a native title lookup fails or an integration omits title information
- **THEN** review activity continues and the Inbox retains the last known title or uses the existing label

#### Scenario: Native title changes under an override

- **WHEN** an agent has set an explicit name and its host reports a newer native title
- **THEN** the Inbox keeps the explicit name
- **AND** clearing the explicit name reveals the newer native title

### Requirement: Agent-controlled session display name

The local agent contract SHALL let an authenticated agent set or clear the display name of the session associated with its credentials. A valid change SHALL persist without waiting for human approval and appear in the live Inbox.

#### Scenario: Agent renames its own session

- **WHEN** an authenticated agent sets a valid display name
- **THEN** the Inbox shows the name without a manual reload
- **AND** the name remains effective after reconnecting or restarting ReviewHatch

#### Scenario: Rename request is invalid or unauthorized

- **WHEN** a name exceeds the supported length, contains invalid control characters, or the request lacks that session's credentials
- **THEN** the update is refused and the stored name remains intact

### Requirement: Stable ownership across renames

ReviewHatch SHALL use the existing session identity for review association, permissions, and feedback delivery. Names and logos SHALL be presentation metadata.

#### Scenario: Two sessions use the same name

- **WHEN** two sessions share a display name, including sessions from the same provider
- **THEN** both sessions remain separately selectable and can be distinguished in the Inbox
- **AND** new submissions and feedback continue to reach the correct session

#### Scenario: An open review's session changes names

- **WHEN** a reviewer has a review open with an unsent draft and its agent changes names
- **THEN** the updated name appears and the selected review, draft, and pending decision stay in place
