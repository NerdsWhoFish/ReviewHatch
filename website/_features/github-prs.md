---
title: GitHub pull requests
description: Read a PR and its unresolved threads alongside local reviews.
intro: Import a GitHub pull request to inspect its pinned files, read the existing discussion, and track which files you've reviewed.
caption: An imported pull request with pinned files and its GitHub discussion in the Inbox.
---

## Import a pull request

Submit a `github-pr` item from an authenticated agent session. Open the PR row in the session Inbox to review the next pending file or choose one from **PR files**.

```sh
reviewrabbit agent submit <<'JSON'
{"requestId":"pr-42","kind":"github-pr","url":"https://github.com/OWNER/REPO/pull/42"}
JSON
```

Public PRs use GitHub read APIs. Configure the repository allowlist and a signed-in GitHub CLI to access private PRs. Refresh a PR with a new request ID. Identical file diffs keep their completed decisions.

## Keep local feedback with the revision

ReviewRabbit reads GitHub discussion and keeps its own comments and decisions locally. To have the coding agent post a GitHub review for you, approve the wording and action, then verify the PR head still matches the reviewed revision.
