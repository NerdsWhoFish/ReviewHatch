# GitHub pull request review

## Purpose

ReviewHatch lets a human and an agent review GitHub pull request changes together in the existing Inbox, with decisions and annotations tied to the source revision.

## ADDED Requirements

### Requirement: Open an existing GitHub pull request for review

ReviewHatch SHALL let an authenticated agent open an existing GitHub.com pull request for review using the existing agent submission CLI. The originating session's Inbox SHALL show one entry for the pull request. The response SHALL identify the revision and new or reused file review IDs without waiting for human review.

#### Scenario: Review a coworker's pull request

- **WHEN** a reviewer asks their agent to review a coworker's existing GitHub PR with three changed files
- **THEN** the existing Inbox shows one pull request entry with three files in the requesting agent's session
- **AND** the reviewer can switch between files and decide on each one independently
- **AND** a retry of the same import returns the same file items and preserves their reviews

#### Scenario: GitHub returns an incomplete manifest

- **WHEN** permission, rate limits, or upstream truncation prevent ReviewHatch from establishing the full changed-file manifest
- **THEN** ReviewHatch reports the reason and leaves previously published review items intact
- **AND** the Inbox exposes no partial import

#### Scenario: Dismiss and later reopen a pull request review

- **WHEN** the reviewer dismisses the pull request from ReviewHatch
- **THEN** the entry disappears and its pending file reviews are dismissed without generating feedback or changing GitHub
- **AND** a fresh import brings back unfinished files and retains completed decisions for identical changes

### Requirement: Revision-specific file review

Each file item SHALL represent the exact before and after sides of a PR revision, using the merge base and head. ReviewHatch SHALL retain both paths for renamed files and identify unsupported content in its own file item.

#### Scenario: Open a renamed or deleted file

- **WHEN** a reviewer opens a rename or deletion
- **THEN** the old side uses the original path at the merge base
- **AND** a rename shows the new path at the head and a deletion shows the absent new side

#### Scenario: Import a changed pull request

- **WHEN** the agent refreshes a PR after its head or merge base changes
- **THEN** newly changed or unreviewed files appear in the pull request's Inbox entry at the new revision
- **AND** completed decisions for identical file changes carry forward without another review item
- **AND** old links, decisions, and annotations remain readable against their original revisions
- **AND** an attempted new decision on an old revision conflicts without discarding the reviewer's draft
- **AND** historical file reviews show that new feedback is unavailable before a reviewer starts drafting

#### Scenario: Open unsupported content

- **WHEN** a changed file's binary, oversized, or unsupported content cannot be rendered as text
- **THEN** the item shows its metadata and limitation and supports a general comment and local review decision

### Requirement: Resume a pull request in a different session

ReviewHatch SHALL persist local per-file review progress in a private JSON file at `~/.config/reviewhatch/github/{org}/{repo}/{pr}.JSON` by default. A new agent session SHALL reuse completed decisions for identical file changes and receive actionable items for files that changed or remain unreviewed.

#### Scenario: Resume after a coworker pushes an update

- **WHEN** a reviewer reviews two of three files and later opens the PR with a different agent after one reviewed file changes
- **THEN** the reviewed file whose change stayed identical keeps its recorded decision
- **AND** the changed file and the unreviewed file show up in the new agent's Inbox
- **AND** decisions on those items go to the new agent while prior comments remain attached to their original revisions

### Requirement: Agent walkthrough annotations

Agents SHALL use the existing `reviewhatch agent annotate` command to add attributed general, single-line, and multiline annotations to a file review revision. ReviewHatch SHALL validate anchors against the exact old or new side and reject annotations from other sessions.

#### Scenario: Review an agent-annotated change

- **WHEN** an agent supplies a note for a range of removed lines and another note explaining the file overall
- **THEN** the existing file item shows the range note beside the old-side code and the general note with the review
- **AND** each note uses the existing agent attribution

#### Scenario: Send an annotation for a stale or different review

- **WHEN** the annotation revision, owner, file, or line anchor does not match the file review
- **THEN** ReviewHatch rejects the annotation and preserves the current notes

### Requirement: Import GitHub discussion as annotations

ReviewHatch SHALL display unresolved review threads and their replies, PR conversation comments, and nonempty submitted review summaries as read-only annotations. Each annotation SHALL identify its GitHub author and link to the original comment. Eligible file threads SHALL appear at verified diff anchors. PR-wide comments SHALL appear in general review notes.

#### Scenario: Open a pull request with GitHub discussion

- **WHEN** a PR contains an unresolved line thread by a human, a bot reply, a resolved thread, and a PR-wide comment
- **THEN** the unresolved thread and its reply appear at the matching diff anchor with their respective GitHub usernames
- **AND** the PR-wide comment appears under general review notes and the resolved thread is absent from the active view

#### Scenario: An unresolved thread points to outdated code

- **WHEN** an unresolved GitHub thread's original anchor cannot be verified against the displayed diff
- **THEN** the thread stays visible as a general note with its original location and source link

#### Scenario: Resume after GitHub discussion changes

- **WHEN** the agent reopens the PR after a comment is edited or a thread is resolved
- **THEN** ReviewHatch refreshes imported annotations without duplicates or changes to local drafts and decisions
- **AND** an incomplete refresh shows that discussion is unavailable or stale and the file review remains usable

#### Scenario: Refresh when no file needs another review

- **WHEN** all completed file decisions carry forward after a refresh
- **THEN** the requesting agent's Inbox shows a read-only discussion item for the refreshed revision
- **AND** old file reviews keep their original diffs and discussion

### Requirement: Shared Inbox and review tools

ReviewHatch SHALL present PR file items through the existing Inbox and diff review controls on desktop and mobile. Available source and configured tools SHALL support existing syntax highlighting, range comments, and read-only language-server navigation.

#### Scenario: Follow a definition into an unchanged file

- **WHEN** the reviewer follows a symbol from a changed line and the selected side's snapshot contains the definition
- **THEN** the existing source preview displays the definition from that side's exact revision

#### Scenario: Review a PR larger than the recent activity limit

- **WHEN** a pull request has more files awaiting review than the Inbox recent activity limit
- **THEN** each pending file remains available through the same Inbox behavior used for other pending reviews

### Requirement: Non-blocking analysis for pull request reviews

PR files SHALL open and accept decisions as soon as their diff is available, independently of lint or language-server readiness, findings, and failures. ReviewHatch SHALL show advisory findings inline when they match a file line at the reviewed revision, and show unanchored findings and named tool failures in the existing findings area.

#### Scenario: Review while tools are starting

- **WHEN** the diff is available and lint or language-server preparation is still running
- **THEN** the reviewer can open the file, leave comments, and submit a decision
- **AND** findings that arrive later appear on the matching revision without disturbing an open draft

#### Scenario: A required local check would reject the same code

- **WHEN** a PR check reports an error finding or a configured tool fails to start
- **THEN** ReviewHatch shows the finding or named failure as advisory information
- **AND** the reviewer can still open and complete the file review

### Requirement: Local decisions and automatic feedback

Human decisions and comments SHALL stay in ReviewHatch. Marking a file reviewed, requesting changes, or submitting feedback SHALL target the exact file revision and SHALL use the existing feedback delivery and prompt library for the originating agent. GitHub access for this workflow SHALL be read-only.

#### Scenario: Ask the agent a question before deciding on a file

- **WHEN** a reviewer sends saved inline or general notes from a pending file using **Send to agent**
- **THEN** ReviewHatch delivers those notes with the pinned PR revision and file context to the originating agent
- **AND** the notes appear on the file review, which remains open and pending a separate decision
- **AND** if the item no longer accepts questions, the submission conflicts and the draft remains available

#### Scenario: Request changes on one file from a phone

- **WHEN** a reviewer submits a range comment and requests changes on one file
- **THEN** that file records the decision and its sibling files keep their own decisions
- **AND** the originating agent receives the PR revision, path, and human feedback automatically
- **AND** the payload excludes the agent's walkthrough and imported GitHub annotations

#### Scenario: Inspect a repository without a permitted credential

- **WHEN** an agent tries to open a private PR for review that the host has not authorized
- **THEN** ReviewHatch rejects the import without creating Inbox items or disclosing repository contents

### Requirement: Agent guidance for GitHub follow-through

The ReviewHatch agent guidance SHALL explain how to review a coworker's PR with the existing submission, annotations, and feedback workflow. It SHALL explain how to suggest GitHub inline comments and an overall review and how to post them with `gh` after explicit human authorization.

#### Scenario: Prepare a GitHub review from local feedback

- **WHEN** the human finishes a ReviewHatch review and wants to respond on GitHub
- **THEN** the documented workflow has the agent present the proposed inline comments and overall GitHub action for approval
- **AND** after approval the agent checks the current PR head and uses `gh` to submit the approved review to GitHub
- **AND** the ReviewHatch workflow itself uses read-only GitHub access
