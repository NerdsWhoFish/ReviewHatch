---
title: Local change reviews
description: Review the whole worktree before publishing a branch.
intro: Inspect one frozen change after the edit-by-edit work is done.
caption: The Inbox presents the full local change as a single review.
---

## Open a checkpoint

Ask the coding agent to run `reviewrabbit agent review-change` from its trusted Git worktree. The command returns an Inbox link. The review includes committed, staged, unstaged, and eligible untracked files compared with a local merge base. Add `--base REF` to select a different base.

## Check before publishing

After a human approves, run `reviewrabbit agent change-status REVIEW_ID`. It reports `readyToPublish: true` when the approved contents still match and are committed. A changed worktree needs a fresh review. These commands leave files, commits, and remotes untouched.
