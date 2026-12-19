# Run required checks and agent review before writes

- **Status** Accepted

## Context and problem statement

An after-write lint or review stage can tell the coding agent what failed, but the rejected change is already on disk. Waiting for the coding agent's full turn also delays feedback while it does unrelated work. Operators need to see where a held edit is and be able to leave notes while reviewers work.

## Considered options

- Apply edits immediately and consolidate checks at turn end. This supports temporarily inconsistent changes and delays feedback until after they reach disk.
- Check every tool call independently. This gives fast feedback and misses coordinated edits already submitted by a host that can run tools in parallel.
- Hold edits and join already submitted compatible writes for a bounded time. Check a frozen batch before releasing each held tool call.

## Decision outcome

Run lint, configured language-server checks, and enabled agent reviews in that order in both review modes. Each stage sees the frozen proposal. Reviewers receive the diffs and existing check findings. A failure of required lint or language-server checks returns to the originating tool and stops the pipeline. A non-blocking reviewer denial also rejects the write and includes any saved human notes. Skipped reviewer assignments remain visible. In blocking mode, reviewer verdicts inform the human's final decision. The Inbox shows each active stage and allows revision-bound notes while reviewers run.

Group disjoint Codex proposals that arrive in the same collection window for the same native turn, scope, and mode. Use the current tool call for sequential writes, including Claude's edit hooks. The coding agent continues to work against the live project. Existing turn checks can settle edits released by older brokers. [ADR 0010](0010-lint-non-blocking-edits-at-turn-boundaries.md)

## Consequences

- Required checks can return feedback before a rejected edit reaches disk. Non-blocking hooks wait for reviewer work when profiles are enabled.
- Coordinated sequential changes can fail required checks midway. A native multi-file operation gets checked together.
- Grouped calls share a decision and report their individual application outcomes. The host still applies each released call.
- A matching language server's reported error can block a write. Push-only servers may publish too late for the observation window. Servers with pull diagnostics provide an explicit result.
