# Review a frozen local change before publication

- **Status** Accepted
- **Date** 2026-12-15

## Context and problem statement

Edit reviews gate individual tool calls. An agent can still assemble a branch from multiple edits, and the reviewer needs one checkpoint before a remote branch or pull request is created. The worktree can change after a reviewer opens a checkpoint.

## Considered options

- Resubmit the branch diff as an edit review. This reuses the edit gate but ties approval to an edit tool that already ran.
- Let the agent supply a patch attachment. This is easy to queue but cannot prove the attachment covers the worktree or the branch being published.
- Capture the local change on the broker and verify it again when checking publication readiness. This requires another read of the authorized worktree.

## Decision outcome

Use a separate full-change review. Capture changes against the merge base of a local ref and store the files shown in the Inbox. Enumerate Git trees and worktree paths, then read the files directly so Git clean filters cannot run during capture. Approval belongs to that captured content. Before publication, the agent checks that the approval still matches and that the reviewed content is committed.

## Consequences

- Reviewers can ask questions and make a decision without authorizing a file write.
- Committing the same reviewed content can make an approval ready for publication. A different change needs a fresh review.
- The scan has bounded input, file count, and execution time. A limit or unsupported entry prevents presenting an incomplete review for approval.
- The review remains a local agent workflow. Publication requires the user's authorization.
