# Tasks

## 1. Open an existing pull request

- [x] 1.1 Add GitHub PR input to `reviewhatch agent submit` and document the request and response. Test URL validation, private repository authorization, stable file review IDs on retry, and compatibility with existing edit and Markdown inputs.
- [x] 1.2 Load a complete changed-file manifest and both exact revisions. Cover fork heads, unsupported files, renames, pagination, and changes during import. Verify traces exclude credentials, source, and repository identifiers.

## 2. Remember local reviews

- [x] 2.1 Persist per-file progress in the private per-PR JSON file. Verify atomic replacement, concurrent import and decision handling, and recovery from a missed checkpoint update. Document the file location and contents.
- [x] 2.2 Carry forward completed decisions for identical file changes. Test resuming the same PR in another agent session, new revisions with mixed changed and unchanged files, superseded item decisions, and retention of previous review history.
- [x] 2.3 Store per-file decisions and send automatic feedback to the correct agent. Verify retries, revision conflicts, exclusion of agent notes, and read-only GitHub requests.

## 3. Reuse the Inbox and agent workflow

- [x] 3.1 Wire per-file PR items through normal Inbox rows, the existing diff, and the existing annotation CLI. Verify side and range anchors, attribution, mobile and desktop review controls, and pending items above the recent activity limit.
- [x] 3.2 Run lint and language-server preparation independently of PR file review. Verify a slow or failing tool leaves the file open and its decision controls available, late findings appear at the correct revision and line without disturbing drafts, and navigation can find definitions in unchanged code.
- [x] 3.3 Load paginated GitHub discussion and show it through the existing annotation UI. Verify unresolved threads and replies, PR-wide comments, human and bot attribution, outdated anchors, refresh deduplication, failed discussion reads, and exclusion from feedback delivery.
- [x] 3.4 Update the existing agent skill and guide with a coworker PR walkthrough. Demonstrate opening the review, reading imported discussion, adding annotations, receiving feedback, proposing inline and overall GitHub feedback, checking the head again, and posting the approved review with `gh`.

## 4. Verify the full workflow

- [x] 4.1 Run the full test suite and packaged build. Exercise an existing multi-file GitHub PR in two agent sessions with a revision change, including local feedback delivery and carry-forward of completed unchanged files.
