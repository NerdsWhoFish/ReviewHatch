# Reuse isolated language servers across review requests

- **Status** Accepted
- **Date** 2026-12-15

## Context and problem statement

Edit and pull request reviews resolve code against frozen source trees. Starting a new language server for every request discards the workspace state that makes repeated navigation fast. Each snapshot side still needs its own source, writable scratch space, and process permissions.

## Considered options

- Keep one process per request and share a disk cache. This preserves the existing process isolation but repeats initialization and discards the server's in-memory state.
- Run one process per language across reviews. This could retain more cached state but would require one sandbox to read unrelated review trees and depend on each server's support for multiple workspaces.
- Reuse a sandboxed process for a snapshot side, project root, and configured profile. This retains workspace state with the same filesystem and network restrictions as a single request.

## Decision outcome

Reuse a sandboxed process for each active snapshot side, project root, and profile. Bound the number of sessions separately from required lint and expire them when idle. Use the frozen source for every opened document. Cancel an abandoned navigation request through LSP and let its bounded exchange finish. Discard the process if the exchange reaches its deadline or the connection fails.

### Consequences

- Reviewers can reuse the server across navigation actions and files in the same workspace.
- The first request can still wait for workspace loading. A cold workspace can wait for capacity if other sessions are busy.
- Warm sessions retain memory and scratch files until eviction, idle expiry, or broker shutdown.
