# Collect native edits in an explicit queue

- **Status** Accepted

## Context and problem statement

Some coding agents submit edits in separate tool calls. Required checks may reject the first half of a coordinated change before the second edit arrives. A sequential host cannot issue a second edit or a resume command while its first edit hook is still waiting.

## Considered options

- Expand the automatic collection window. This groups some parallel calls and still leaves a sequential host waiting.
- Give the coding agent a staged workspace. Successive edits can see each other, at the cost of routing reads and writes through a second project tree.
- Acknowledge queued native proposals promptly and review a combined, explicitly resumed revision.

## Decision outcome

An authenticated native thread can hold a queue for a single trusted project. Native hooks preview edits against the live project. When the queue accepts a proposal, the hook prevents the original tool call from writing and tells the coding agent the proposal is off disk. Hold together disjoint targets, including edits from different turns. Supply overlapping edits in a single native tool call. Mixed ignored and reviewed targets cannot join a queue.

Resume freezes one revision and runs the pre-write stages in [ADR 0013](0013-run-checks-before-native-writes.md). The broker applies the exact approved bytes after checking the live baseline again. Cancellation before application, expiry, and a failed review leave queued changes off disk.

## Consequences

- An agent can propose an implementation and its tests before either is checked or written.
- Reads and subsequent previews still see the live working tree. A dependent edit may need a multi-file patch.
- Application has one group decision and per-file outcome reporting. Filesystem failures can require rollback or recovery.
