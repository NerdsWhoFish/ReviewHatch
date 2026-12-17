# Design

## Context

The native agent CLI already resolves a ReviewHatch session on the host and can add attributed line, range, or general annotations to a review ID and revision. The Inbox groups those items by native session. Its diff component and snapshot-backed code navigation work on exact before and after contents. Edit decisions currently use a live waiter and may release a local write. A coworker's GitHub PR is a read-only source for the shared review. The reviewer gives the agent a URL and the agent loads the changes and adds explanations. Local decisions for these already committed changes have no write waiter.

Fjord's GitHub loader and archive reader provide a reference for bounded pagination, exact merge-base and head source retrieval, and isolated navigation. ReviewHatch owns persistence, Inbox display, and feedback routing. [Fjord review workflow](https://github.com/NerdsWhoFish/fjord#review-workflow) · [GitHub pull request API](https://docs.github.com/en/rest/pulls/pulls#list-pull-requests-files)

## Goals / Non-Goals

### Goals

- Open an annotated PR walkthrough in the existing Inbox and review each changed file independently.
- Keep comments, checks, code navigation, and decisions tied to the source revision and originating session.
- Reuse the agent submission and annotation commands, and deliver human feedback through the prompt library.
- Remember completed file reviews across agent sessions without asking the reviewer to repeat unchanged work.

### Non-Goals

- GitHub write actions, two-way discussion synchronization, and PR merge automation.
- GitHub Enterprise Server, automatic PR discovery, and background polling for new commits.

## Decisions

### Import immutable PR revisions through the agent CLI

Extend `reviewhatch agent submit` with a GitHub PR input that accepts a canonical GitHub.com PR URL. It uses the authenticated agent Unix socket and returns one review ID and revision per pending file, plus the files carried forward. The existing edit and Markdown input and response formats continue to apply to those submissions. The server validates the URL and authorizes the requesting session. GitHub reads use the host's existing GitHub CLI identity with read access, plus anonymous public reads when no credential is needed. Private PR access requires explicit operator authorization for that repository on the host. Keep credentials on the host and away from browser payloads, sandboxed tools, URLs, arguments, and logs.

Use GitHub PR metadata and a bounded changed-file manifest. Resolve the base tip, merge base, and head SHAs, then obtain text from immutable revisions. The merge base supplies the old side and the head supplies the new side. Preserve both old and new paths for a rename, including anchors on the removed side. Resolve fork heads through verified PR metadata. Compare PR metadata again before committing the import so a force-push or base change during pagination cannot mix two revisions. Treat an incomplete file manifest as a retryable import failure. Show binary, oversized, and unsupported files as clearly labelled metadata-only review items.

Fjord already implements several of these GitHub reads and safety checks. Reuse the relevant approach and fixtures without coupling ReviewHatch to Fjord's browser session or GitHub submission path. A dedicated PR source keeps the native edit gate tied to local tool calls.

### Resume per-file progress across revisions and sessions

Record a validated repository identity, PR number, revision, and per-file disposition in `~/.config/reviewhatch/github/{org}/{repo}/{pr}.JSON`. For a custom config path, store the file in the same relative location beside that config. Use a versioned private file with a temporary write and atomic rename. Derive path segments from validated GitHub identity. Keep the existing review database authoritative for decisions and feedback and reconcile the JSON checkpoint from committed decisions on resume after a failed write or restart. Serialize same-PR imports and decisions so concurrent sessions cannot replace a newer checkpoint.

Compare each file's old and new paths, status, modes, and exact content identities. Carry a completed file's decision forward only when that change is identical. Create normal Inbox items only for new, changed, or still-unreviewed files. A removed file leaves the active review set. A previous request for changes retains its disposition until the file changes. Same-session retries reuse existing items. When a new agent resumes unfinished work, supersede the previous unfinished items for that PR and route new decisions to the resuming session. Historical links, decisions, and annotations remain tied to the source revision. An attempt to decide a superseded item returns a conflict and keeps the draft recoverable.

Show one row per pull request in the requesting session's Inbox. Open the next pending file and let the reviewer switch files from the review. Keep per-file IDs, annotations, and decision handling. Count the row once for pending and recent activity and retain the favicon and sound. The agent command returns after import and never waits on individual decisions.

Dismiss the entire PR locally. Record the dismissal and mark outstanding files dismissed in the same database transaction. Completed decisions and historical links remain available. A fresh import clears the dismissal and reopens unfinished work. Bind dismissal to the import generation so a stale browser cannot dismiss a newer import of the same head.

### Bring GitHub discussion into the existing notes UI

Use GitHub's GraphQL review threads for resolution state, file and diff anchors, and replies. Read PR conversation comments and the nonempty bodies of submitted reviews through the existing GitHub read client, following Fjord's conversation loader. Paginate threads, replies, and PR-wide comments under the same host credential and repository authorization as the PR import. Refresh the discussion when an agent opens or resumes a PR, including when the head is unchanged. Slow or unavailable discussion reads leave the file reviews usable and show a discussion-specific notice. Keep any previously loaded annotations visible with their last refresh status until a complete refresh succeeds. [GitHub review threads](https://docs.github.com/en/graphql/reference/pulls#pullrequestreviewthread) · [PR conversation comments](https://docs.github.com/en/rest/issues/comments#list-issue-comments) · [Submitted reviews](https://docs.github.com/en/rest/pulls/reviews#list-reviews-for-a-pull-request)

Render each imported comment in the existing annotation UI with its GitHub username and a link to the source comment. Preserve bot names and attribute replies to their own authors. Use a neutral label if GitHub provides no author. Keep PR-wide annotations shared across the file reviews for that PR. Group inline threads with their replies at a verified path, side, and line or range on the displayed revision. An outdated or unverifiable anchor becomes a file-level note with its original location and source link. Use a PR-wide note when the file is unavailable.

Store GitHub comment and thread IDs with their source metadata. A successful refresh merges by stable ID, reflects edited comments and resolution changes, and avoids duplicate notes. Resolved threads leave the active annotation view. Prior revision snapshots retain their imported discussion. Preserve all local notes, drafts, and decisions. Imported comments are read-only, use the existing safe annotation rendering, and stay out of automatic feedback payloads.

### Reuse review tools with local decisions

Publish the file items once their diffs are ready. Use the existing syntax highlighting, line and range selection, and note UI immediately. Run configured linters and prepare isolated language-server navigation in the background. Reuse bounded source snapshots for the revision where possible, including unchanged definition targets. Preserve the existing sandbox and source restrictions for untrusted PRs.

Treat tool findings as advisory because the PR author owns any fixes. As results arrive, attach findings to the matching revision and line through the existing inline findings UI. Keep unanchored findings and named tool failures visible in the existing findings area. Update the open review without disturbing drafts. Tool readiness, findings, and failures leave file reviews open and their decision controls available.

Use `reviewhatch agent annotate` with the returned file review ID and revision for initial and later notes. Validate anchor ranges against the matching side and revision. Show the existing agent attribution and logo. Render general file notes and inline notes on both sides of the diff. Keep agent-authored text out of feedback returned to the agent.

A human can mark a file reviewed, request changes, or leave feedback. Persist that decision and queue feedback to the originating agent together. Reuse configured prompt templates and include the PR, revision, file, and human comments when needed. PR reviews never release an edit or mutate the checkout. The GitHub integration performs reads only.

Extend the existing ReviewHatch agent skill and integration guide. Walk the agent through reading the coworker's PR, opening the per-file items, annotating tricky changes, and collecting human feedback. Show how to draft review comments on exact GitHub diff lines and suggest an overall comment, request changes, or approval. After the reviewer explicitly authorizes the final content and action, the agent can use `gh` outside ReviewHatch. The guidance checks the head SHA again before posting and prompts the agent to revisit stale or unmappable comments with the reviewer.

## Risks / Trade-offs

- Large PRs can exhaust snapshot limits. Bound imports, reuse snapshots across their file items, and display specific source or tooling limitations.
- GitHub can change during import. Recheck the revision before publishing the batch and keep reviewed files pinned to immutable SHAs.
- Fork content can contain malicious files or instructions. Treat source and annotations as untrusted input, extract only safe paths, and run tools in the existing sandbox with network and credential restrictions.
- A PR may contain many file items. Carry completed unchanged files forward and preserve normal Inbox behavior for files that still need review.

## Migration Plan

Add source and revision fields alongside existing review records. Records without PR fields continue to use their current edit or Markdown behavior. Gate migration and rollback on tests that open an existing Inbox database and retain its review history. A rollback must preserve PR snapshots and decisions for later recovery.
