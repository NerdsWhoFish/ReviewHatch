# Proposal

## Why

ReviewHatch currently gives every agent session the same icon and usually labels it with the provider and a fragment of its native ID. When several sessions run at once, a provider mark and a meaningful session name make it easier to pick the right review.

## What Changes

- Show a locally bundled logo beside sessions from recognized providers, starting with Codex and Claude Code. Keep a generic mark available for other integrations.
- Let an agent set or clear the display name of its own ReviewHatch session. Use the native session title when the agent has supplied no override and the host exposes a title. Keep the existing fallback available for unnamed sessions.
- Show name updates in the live Inbox and keep the session's reviews, drafts, and feedback associated with the same session.
- Follow Plannotator's separation of provider marks, session labels, and session IDs. ReviewHatch uses an agent-set label and native title for this first change.

## Capabilities

### New Capabilities

- `agent-session-identity` covers session display names, native title discovery, and provider marks for the Inbox.

### Modified Capabilities

## Impact

- Session metadata in the local store, the agent integration API and CLI, and the Codex and Claude Code adapters.
- The Inbox sidebar, the mobile session picker, and the visible session labels in the queue and review view.
- Verification of the existing review and feedback association across renames, including sessions created before the change.
