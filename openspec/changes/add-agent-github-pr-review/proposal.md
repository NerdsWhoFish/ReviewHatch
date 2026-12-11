# Proposal

## Why

A coworker can ask for review of a GitHub pull request they opened. The reviewer should be able to give their agent the PR URL and review it together in ReviewHatch, using the existing Inbox, annotations, and code navigation.

## What Changes

- Let an agent open an existing GitHub pull request for review from the URL the reviewer provides and include an annotated walkthrough.
- Put one independently reviewable item per changed file in the originating agent's Inbox, using the normal Inbox rows.
- Show unresolved GitHub review threads and PR-wide discussion as annotations, with each comment and reply attributed to its GitHub user or bot.
- Preserve both sides at the exact reviewed revision. Open the diff as soon as its source is available. Run linters and prepare language-server navigation in the background, and show their findings inline as they arrive.
- Keep local review progress in `~/.config/reviewhatch/github/{org}/{repo}/{pr}.JSON`. Reopening the PR in a new agent session or after a push brings forward decisions for unchanged files.
- Use the existing annotation CLI and feedback delivery. Document how the agent can use `gh` to draft and, after explicit approval, post inline feedback and an overall GitHub review.

## Capabilities

### New Capabilities

- `github-pull-request-review` covers agent-assisted review of existing pull requests, per-file Inbox review, revision tracking, and annotated walkthroughs.

### Modified Capabilities

None.

## Impact

The change adds PR input to the existing agent submission command and a local progress file. It reuses the Inbox, diff tools, annotation command, and feedback pipeline. ReviewHatch reads GitHub through the host's configured identity when authentication is required.
