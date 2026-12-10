# Design

## Context

The broker keys registration by provider, native session ID, and authorized root. The first registration persists a single `name`. Later registrations authenticate the same session and return it unchanged. The native hooks create a provider-and-ID label, and the sidebar uses a generic terminal mark.

Plannotator keeps provider marks separate from session labels and uses a host title when a higher-priority label is absent. Its sidebar can also show person-assigned names and custom faces. [Plannotator session labels](https://github.com/backnotprop/plannotator/blob/1773fbff57d5ac4c6b43f4e6802e229a5e77da21/packages/inbox/sessionLabels.ts) · [Plannotator provider marks](https://github.com/backnotprop/plannotator/blob/1773fbff57d5ac4c6b43f4e6802e229a5e77da21/packages/inbox/icons.tsx)

## Goals and Scope

- Make a rename a small authenticated metadata update independent of the edit gate.
- Reuse the existing Inbox event stream, session routes, and native integration boundaries.
- Keep reviewer-managed aliases, custom icon uploads, and renaming the upstream host session outside this change.

## Decisions

### Persist the name sources independently

Retain the existing stored label as the fallback and add optional native-title and explicit-name fields. Resolve the browser-facing `name` from the explicit name, then the latest authoritative native title, then the fallback. Existing clients still receive `name` and existing records load without a rewrite. A single mutable label would lose the host title when an override is set and allow repeated hook registration to erase an explicit name.

Add an authenticated session-name operation to the local agent API and a CLI entry point that reuses the current session credential. Setting a name takes a trimmed, bounded single-line string. Clearing is explicit. The session comes from the credential, so the request does not select another session by name or ID. Store only actual changes and signal the existing Inbox stream once per change.

### Read native titles through existing integrations

- **Codex** reads the matching thread's `name` through the configured app-server socket, using `thread/read` without turns. Reuse the thread and workspace checks used for delivery. Fetch at session start and refresh opportunistically at later activity with a short bound and coalescing per session. [Codex thread metadata](https://learn.chatgpt.com/docs/app-server#read-a-stored-thread-without-resuming)
- **Claude Code** reads the documented `session_title` on SessionStart or UserPromptSubmit. Use only metadata associated with the current hook session. [Claude Code hook input](https://code.claude.com/docs/en/hooks#sessionstart-input)
- Other adapters can supply an observed native title through the integration contract. A successful authoritative clear and unavailable metadata are distinct. Preserve the cached title when a host omits metadata without asserting a clear.

Apply a strict timeout and keep title discovery off the blocking edit path. Transcript scanning was considered. It requires broader access to private conversation data and couples this feature to host storage formats. A lookup error leaves the gate and feedback worker running.

### Bundle a provider mark map in the frontend

Map the known provider identifiers to locally shipped, approved marks and accessible text labels. Unknown providers use the generic mark. Keep the browser API free of agent-supplied image URLs or markup. Remote icons were considered. They add an external dependency to a local review surface and reveal page activity to the image host.

Use one label formatter across the Inbox surfaces. When two sessions would read identically, show a short stable disambiguator based on ReviewHatch's session ID, with text available to assistive technology. Keep the sidebar row keys and route values based on the stable ID so a name change does not remount the review or drafts.

## Risks and Trade-offs

- Host titles may arrive late or be unavailable for some clients. Show the current fallback immediately and refresh when supported metadata arrives.
- A native refresh can race with a rename. Update the two sources separately and emit an event only after the metadata change commits.
- Provider marks need permission to ship. Verify asset provenance before bundling and use the generic mark where an approved asset is unavailable.
- Agent-supplied titles can contain private or misleading content. Render them as plain text, retain provider attribution, and omit titles, IDs, and paths from telemetry. Measure only bounded lookup and update outcomes.

## Migration Plan

Read legacy sessions with their existing names. Populate the optional metadata on later activity or on an explicit rename. Rolling back leaves the existing fallback label, session identity, and review history readable by the earlier version.
