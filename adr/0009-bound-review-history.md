# Bound review history and index the Inbox projection

- **Status** Proposed
- **Date** 2026-12-17

## Context and problem statement

ReviewHatch kept every review, delivery, and request record forever. A review stores full before and after file bodies, up to 8 MiB each. The Inbox decoded every stored review on each `GET /api/inbox`, and every SSE `changed` event makes each open browser fetch it again. The delivery loop and feedback claims scanned every delivery each second. Cost grew with total history rather than with current work, and nothing ever reclaimed the space.

## Considered options

- Keep history forever and only add indexes. Reads stop decoding file bodies, but the database still grows without bound and old file contents stay on disk indefinitely.
- Cap history by count per session. Predictable size, but a busy session loses yesterday's work while an idle one keeps months of it, and the cap interacts badly with `inbox.recent_activity_limit`.
- Prune finished reviews by age, with indexes for the Inbox and delivery loop. Bounded growth that operators can reason about in days, with a setting to keep everything.

## Decision outcome

Prune finished reviews by age and maintain derived indexes.

- `inbox.history_retention_days` defaults to 30. Zero keeps history forever. ReviewHatch prunes at startup and hourly while running.
- A review is eligible only when its last update is older than the window, its status is not linting, pending, or released, and it has no open delivery (pending, notified, waking, or claimed). GitHub pull request files are never pruned by this policy because the pull request progress record references them.
- Pruning removes the review, its deliveries, its request replay key, and any detached approval reference in one transaction per batch of 256 reviews.
- Three derived buckets are maintained on every write: review summaries (the Inbox projection without file bodies), active reviews, and open deliveries. The first start after upgrading builds them from existing records in the same transaction that creates them.

### Consequences

- Good: Inbox, SSE refreshes, the delivery loop, and restart recovery cost scales with current work and the retention window, not with lifetime history.
- Good: old file contents no longer stay on disk indefinitely.
- Bad: review links older than the window return 404. Operators who need an archive set the window to 0.
- Bad: a request ID replayed after its review was pruned creates a new review instead of replaying the old disposition. Hooks do not retry across that span in practice.
- Bad: running an older ReviewHatch against an upgraded database writes reviews without updating the indexes. Upgrading again after such a downgrade needs the three derived buckets dropped so they rebuild; the indexes recheck record state so stale entries cannot produce wrong results, but missing entries can hide records from the Inbox.
- Pull request files still accumulate until a lifecycle-aware policy covers them.
