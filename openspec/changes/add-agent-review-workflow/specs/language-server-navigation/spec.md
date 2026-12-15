# Spec Delta

## Purpose

Let reviewers understand the code around a proposed edit using the language server appropriate to the file and review revision.

## ADDED Requirements

### Requirement: Configurable language-server profiles

ReviewHatch SHALL let operators add, replace, or disable language-server profiles in `~/.config/reviewhatch/reviewhatch.yaml`.
Any compatible server using a supported protocol transport SHALL be configurable without adding a language-specific branch to the Inbox.

#### Scenario: Add another language server

- **WHEN** the operator supplies an executable, matching paths, language ID, and workspace settings for a compatible server
- **THEN** the matching review files use that profile
- **AND** a repository or agent cannot select an arbitrary executable in its place

### Requirement: Revision-aware code navigation

ReviewHatch SHALL offer applicable server-advertised navigation and inspection actions from the review UI.
Requests and results SHALL refer to the source side and revision the reviewer selected.

#### Scenario: Navigate from a changed line

- **WHEN** a reviewer requests definition, references, or hover for a symbol in a diff
- **THEN** the result is shown in the same Inbox using the selected revision
- **AND** unrelated later edits to the working directory do not replace the reviewed source

#### Scenario: Server lacks a capability

- **WHEN** a server advertises only some navigation and inspection actions
- **THEN** the UI offers the applicable actions and keeps the review usable if the server stops responding

#### Scenario: Navigate repeatedly in the same workspace

- **WHEN** a reviewer makes another navigation request in the same snapshot side, project root, and language-server profile of an edit or pull request review
- **THEN** the broker reuses the healthy language server while that session is active
- **AND** the broker bounds how many sessions it keeps and stops idle sessions
- **AND** requests for a different snapshot side, project root, or profile use a separate sandboxed session

### Requirement: Read-only review tooling

Code intelligence SHALL keep the live checkout unchanged and restrict navigation and tool access to the review workspace and approved runtime paths.
Proposed fixes or rename results SHALL be available only as previews when supported.

#### Scenario: Server returns a change suggestion

- **WHEN** a server offers a code action or rename with source edits
- **THEN** the reviewer can inspect a preview within the review
- **AND** no edits or arbitrary server commands are executed as a consequence of inspecting it
