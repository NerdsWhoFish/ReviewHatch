---
title: Edit queues
description: Review an implementation and its tests in the same batch.
intro: Open a queue when separate tool calls belong to one change. ReviewRabbit holds the proposals off disk and reviews them together.
caption: A coordinated batch with its implementation and test in one review.
featured: true
---

## Hold, propose, and resume

1. Run `reviewrabbit queue hold` from the originating session.
2. Propose each edit with the native edit tools. The hook acknowledges the proposal and keeps the files off disk.
3. Run `reviewrabbit queue resume` to run the checks and review the combined diff.

Use `reviewrabbit queue status` to see what is held or `reviewrabbit queue cancel` to discard it. Queued edits stay inside a single trusted project. Group edits to the same file into one tool call. The agent keeps reading the live worktree while it queues proposals.

Codex uses its thread ID automatically. For Claude Code, add `--host claude --session <native-session-id>` after each queue subcommand. Attach [reviewer context](/features/reviewer-context/) before resuming if the batch needs a note.
