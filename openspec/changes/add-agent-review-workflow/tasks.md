# Tasks

## 1. CLI, configuration, and prompts

- [x] 1.1 Recheck and pin the latest stable urfave/cli v3 release. Add documented help, server, setup, validation, and integration entry points, and verify bare invocation and existing environment overrides against the current health endpoint.
- [x] 1.2 Add strict operator YAML for lint profiles, language-server profiles, session defaults, and remote browser settings. Verify missing-file defaults, explicit overrides, duplicate and unknown field errors, and preservation of files on repeated setup.
- [x] 1.3 Seed editable prompt files and implement the event-to-template mapping and typed variables. Verify edited prompts reach both delivery paths, lint templates can iterate over findings, and a missing or invalid template leaves feedback pending without an inline fallback.

## 2. Review broker and agent exchange

- [x] 2.1 Persist agent sessions, immutable before and after review revisions, attributed annotations, dispositions, and pending deliveries in the host's local store. Verify transactional writes, restart recovery, and stable identity when two sessions edit the same path.
- [x] 2.2 Implement and document the versioned local integration contract, with separate credentials from the browser interface. Verify registration, multi-file proposal replay, cancellation, unsupported capability reporting, and refusal to accept a different payload under the same request ID.
- [x] 2.3 Implement default blocking and opt-in non-blocking decisions, leaving lint as a prerequisite in both. Exercise approval, denial, cancellation, stale baselines, changed payloads, and concurrent decisions with the same revision.
- [x] 2.4 Add a durable delivery worker with session and revision correlation, wake or resume support, retry, and acknowledgement tracking. Verify reconnect, uncertain delivery, restart after enqueue, acknowledgement replay, and a permanently unavailable session.
- [ ] 2.5 Document host hook installation and delivery capabilities with Codex and Claude Code as the initial reference integrations. Verify a real integrated edit stays unapplied until the expected verdict, and that an active and an idle session receive feedback automatically without a user message.

## 3. Isolated lint checks

- [x] 3.1 Build the shared review workspace and tool execution boundary. Verify the exact proposed files, filesystem confinement, approved runtime paths, sanitized environment, and bounded execution and output using fixtures that attempt to read or write outside the workspace.
- [x] 3.2 Add trusted project lint configuration discovery and an extensible output mapping to structured findings. Verify precedence with representative native project configurations and a new custom profile that uses only YAML and a compatible linter.
- [x] 3.3 Wire lint results to the gate and prompt library. Verify a violation denies before any write in both modes, that a required-check failure is distinguishable from a finding, and that only a successful check releases a non-blocking edit.

## 4. Review Inbox and annotations

- [x] 4.1 Build the single Inbox and session views with live updates and stored history. Verify simultaneous arrivals stay in their own session groups and never replace the active review or discard drafts.
- [x] 4.2 Build revision-bound file and hunk navigation, inline and general comments, and state-appropriate decision controls. Verify approval with notes, requested changes, and post-apply feedback for a multi-file diff.
- [x] 4.3 Add agent-authored diff annotations and asynchronous Markdown submissions. Verify the agent returns immediately, attribution remains distinct from human comments, and feedback reaches the originating session without creating or completing an edit approval.

## 5. Language-server navigation

- [x] 5.1 Implement trusted stdio profiles and capability negotiation using Fjord's isolated revision-workspace approach as the reference. Verify add, replace, and disable in YAML using multiple servers and a file without a matching profile.
- [x] 5.2 Connect diff selections to definition, references, hover, and capability-supported inspection and preview actions. Verify old and new side positions, non-ASCII text, results outside the approved workspace, read-only rename and fix previews, and recovery after a server error.

## 6. Remote access, browser parity, and diagnostics

- [x] 6.1 Add and document authenticated HTTPS proxy access to one host's Inbox while retaining loopback startup and a separate local agent interface. Verify authentication for page, API and event requests, origin checks for writes, and refused access to agent endpoints from the remote browser.
- [ ] 6.2 Exercise the same action inventory on desktop and a real mobile browser through the authenticated host URL. Verify navigation, draft editing, decisions, and annotation feedback with touch and keyboard, including a reconnect while a draft is open.
- [x] 6.3 Instrument intake, tool execution, storage, and delivery with the existing OTLP path and the approved browser relay. Verify correlation and sanitized payloads in test collectors, including actual browser events and exporter or relay failure behavior.

## 7. End-to-end review

- [x] 7.1 Run one connected demo with multiple agents in one Inbox. Verify a default blocking approval, a lint rejection in non-blocking mode, a later inline comment that wakes the correct agent, and a non-blocking agent annotation visible on desktop and mobile.

## Verification notes

- The connected demo used native Codex for blocking approval, active denial, and idle feedback. A Claude hook fixture exercised non-blocking lint denial and asyncRewake output. The native Claude account was signed out.
- Authenticated desktop Chromium and iOS 26.2 Safari in the simulator both displayed the agent annotation and its delivered feedback. Keyboard, touch emulation, and draft retention across reconnect were exercised in Chromium. Full touch and keyboard parity in mobile Safari remains open.
- Backend OTLP and browser relay traffic reached isolated test collectors. Browser telemetry remains disabled until an operator supplies an approved relay enrollment.
