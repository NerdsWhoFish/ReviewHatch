---
title: Reviewer context
description: Send the reasoning that belongs with a proposed change.
intro: Add notes for the assumptions behind a change, the test plan, or the contract a reviewer should check.
caption: An agent's context note is attached to the frozen proposal.
---

## Add context to the whole batch

With an edit queue open, attach a review-level note before resuming.

```sh
reviewrabbit agent note --queue "The implementation and its regression test belong together."
```

The note travels with the frozen revision to the Inbox and enabled agent reviewers. Use the same host and session flags as the queue commands from Claude Code.

## Point to a specific line in a Codex patch

Use `reviewrabbit agent note --patch-file /path/to/change.patch --line 42-44 src/file.go "Explain the ordering constraint."` and submit that same native patch. ReviewRabbit carries matching notes into the edit review. The patch content and baseline must match.
