# Design

## Context

ReviewHatch already has a Go HTTP server, an embedded React frontend, a loopback health endpoint, and optional OTLP export on `main`.
The completed foundation change is still unarchived.
The design preserves its local runtime behavior and adds the capabilities in [the proposal](proposal.md).

## Goals / Non-Goals

- Share the review and delivery contract across agents while leaving their hook and session APIs at the integration boundary.
- Bind lint, navigation, approval, and feedback to the same revision, even if the live checkout changes.
- Serve the Inbox from the agent host with one UI for local and remote browsers.
- Keep multi-host aggregation, an agent terminal UI, and automatic text rewrites from language-server actions outside this change.

## Decisions

### Keep one broker and one Inbox on each agent host

Keep Go responsible for the review state, integration transport, and tool processes.
Store sessions, immutable review revisions, annotations, decisions, and pending deliveries in transactional local storage.
Use a single ordered event stream to refresh the React Inbox, with a snapshot refresh after reconnect and stable item IDs that preserve an open review.
A dedicated database service or a central broker would add cross-host configuration and source transfer to a workflow that can run on each host.

### Give the agent hosts one documented protocol

Use a versioned local contract for registration, proposed edits, non-blocking annotations, decisions, and delivery acknowledgements.
Bind session identity to the local integration and require a separate request ID and revision on decisions.
Publish examples and reusable command-line entry points for hosts that can express this contract with configuration.
Keep the actual host hook event translation and wake or resume calls outside the review broker.
Support is capability-based. Prove at least two real integration examples with different host behavior, using Codex and Claude Code as the initial verification targets.

A blocking hook can receive the immediate verdict.
Later feedback needs a session delivery path that can reach working and idle agents, reconnect or resume the original session, and acknowledge receipt.
A hook that only fires while an agent is already using tools is insufficient for that path.
Verify each published integration with a real idle session before documenting automatic delivery support.
Avoid treating a terminal paste or an ordinary Inbox reply as proof that a request reached its session.
[Codex app-server and hooks][codex] · [Claude Code hooks][claude]

### Track the patch disposition separately from feedback

Snapshot the mode, authoritative tool payload, baseline, and proposed files at intake.
Run required lint first in both modes.
After lint passes, a blocking request waits for approval and a non-blocking request becomes eligible for release immediately.
Record release and any later apply result separately so the UI can distinguish an authorized edit from a confirmed write.
A denial or stale baseline cannot release that revision.

Recheck live baselines at the closest point the integration controls before execution and reject stale requests rather than approve a refreshed patch.
Where an adapter controls the actual write, serialize its verified compare-and-apply path.
Hooks that hand execution back to another process cannot make a guarantee about unrelated filesystem writes after handoff.
Document what each setup gates, and test that alternate integrated mutation paths are mediated before claiming coverage for a session.

Write each final decision and its outgoing feedback record in the same transaction.
Use a stable delivery ID, acknowledgement tracking, and bounded retries that survive restart.
Correlate delivery to the session and revision, and retry transient failures automatically.
Treat uncertain delivery as pending reconciliation when the host cannot deduplicate a replay.
Keep unanswered or disconnected requests visible and invalidate cancelled or expired waiters.

### Render agent messages from operator files

Provide default files for requests for changes, review feedback, approvals that include feedback, lint findings, and operational messages that are sent to an agent.
Install a default only when its file is absent and make the files the only source of outbound prompt text.
Read the template at render time and pass a typed, documented variable set.
For lint, include the structured findings plus safe context such as review ID and revision.
Treat findings and comments as data, never as templates.
Use a restricted Go text-template environment without filesystem, shell, network, or environment access.
If rendering fails, preserve the decision and retry the pending feedback after the template is repaired.
Native machine-readable decisions and IDs do not need prompt text to be returned successfully.

### Use trusted profiles and isolated tool workspaces

Keep linter and language-server profiles in operator YAML with validated commands, matching rules, and explicit runtime requirements.
Let a registered linter use its own discovered configuration in a trusted project, with explicit operator profile selection taking precedence.
Profiles define how native exit codes and structured output map to findings and rejection rules.
Use bounded canonical diagnostics so tools with machine-readable output can be configured without a new product release, while format adapters cover common output shapes.
The runner supplies the proposed tree and approved dependencies without changing the live checkout.

Follow Fjord's operator-owned stdio profiles, workspace isolation, and selection from initialization capabilities.
The language server should see the correct before or after source, including reviewed multi-file changes, and the client must translate between displayed diff positions and the server's negotiated document positions.
Reuse the applicable isolation and protocol patterns from Fjord after checking their portability and interfaces.
Do not depend directly on another app's internal package or let project files choose executable commands.
Run tools under bounded time, output, temporary storage, and an environment that excludes secrets.
When the available platform cannot safely run a configured profile, surface the check or navigation failure.
[Fjord's language-server ADR][fjord] · [Language Server Protocol][lsp]

### Put all browser workflows inside the same review UI

Use session and review routes inside the current React application.
Give the diff an explicit file navigator and durable line anchors for each side.
Choose responsive layouts for phone-sized and desktop viewports around the same actions and state, including annotation editing, navigation results, and decision submission.
Keep draft comments attached to their revision while other events arrive.
Render agent annotations with independent attribution and keep submitted Markdown inert in the browser.

Keep the existing listener loopback-only by default.
Provide a documented authenticated HTTPS reverse-proxy setup for an agent host, with proxy identity accepted only over a trusted local channel and browser origins validated for state changes.
The remote proxy serves the complete browser UI and browser event stream, while local agent credentials and endpoints remain separate.
An explicit deployment URL such as `https://remote-agents.lan:8443/` allows phones and desktops to use the same Inbox.
An unauthenticated public listener would expose source and write decisions.

### Adopt the v3 CLI and extend existing diagnostics

Use `github.com/urfave/cli/v3` for startup, setup, config checking, and agent integration commands.
Recheck the latest stable v3 release before pinning it.
Preserve bare invocation, existing environment overrides, and the health route.
Load validated operator YAML at `~/.config/reviewhatch/reviewhatch.yaml` with an explicit CLI override for test and administrative use.

Extend the existing Go telemetry around intake, lint and language-server jobs, storage transactions, and delivery.
Use stable attributes and exclude source, paths, comments, prompts, diagnostics text, and credentials from telemetry.
Verify OTLP signals in the approved collection path when deployed, and use the approved browser relay for RUM with an explicit payload allowlist.
Exercise real browser events at the collector when validating that relay, since a successful relay response alone does not establish ingestion.

## Risks / Trade-offs

- Tool latency increases wait time even in non-blocking mode. Run applicable checks with bounded concurrency and timeouts, and expose their progress separately from human review.
- A snapshot may outlive the live workspace or session. Preserve review history and refuse stale or withdrawn write decisions.
- Agent integrations differ in transport and wake behavior. Keep the broker contract small and test each integration's supported execution and feedback paths.
- Lint or LSP can load project-controlled plugins. Run approved tools in isolated workspaces with read-only inputs where possible, and deny unsafe execution.
- Mobile users may reconnect or be interrupted mid-review. Persist drafts and recheck revision identity when submitting a remote or delayed decision.

## Migration Plan

Existing local startup and the health endpoint continue to work after the CLI change.
Create operator configuration, templates, and review storage only through explicit setup or documented defaults.
Roll out integrations by registering sessions and testing lint and delivery before enabling remote access.
To roll back, disable the new integrations and remote entry point before using the previous binary, then retain local review data for a later upgrade.

[codex]: https://learn.chatgpt.com/docs/app-server
[claude]: https://code.claude.com/docs/en/hooks
[fjord]: https://github.com/NerdsWhoFish/fjord/blob/07168447d31d47b18ffc57160050b0dcd96c7ad1/adr/0002-load-operator-defined-language-servers-through-isolated-stdi.md
[lsp]: https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/
