---
name: reviewrabbit
description: Use ReviewRabbit to describe work, send native agent questions, publish a Codex checklist, queue edits and notes, or respond to review feedback.
---

# ReviewRabbit

ReviewRabbit routes work to the Inbox for the current agent session. Use the configured native file tools for edits so the broker can preview, check, and route them. In Claude Code, change a notebook by writing the complete `.ipynb` file with `Write`; ReviewRabbit denies `NotebookEdit` because it cannot preview that tool's output.

If a denial says ReviewRabbit is restarting or unreachable, the hooks already waited about 30 seconds. Wait a few seconds and retry the same edit before reporting a problem. Other denials name the failing stage or check; address that cause instead of retrying unchanged.

## Maintain the session description

Run `reviewrabbit agent describe` once the task is clear. Give the human one short sentence identifying the work they will find in this session's Inbox. Run the command again whenever the task or focus changes, including when you resume a session for different work. Keep todos and progress checklists in the native task list. Leave credentials and sensitive details out of the description.

```sh
reviewrabbit agent describe "Add retry handling to failed imports"
```

Run it from the originating session's trusted directory. Codex uses `CODEX_THREAD_ID` automatically. Use `--host claude --session <native-session-id>` for Claude Code or the registered `REVIEWRABBIT_AGENT_TOKEN` for a custom adapter. Keep the description while the session is idle so the reviewer can recognize the work. Use `reviewrabbit agent describe --clear` when the reviewer wants it removed.

## Questions and tasks

- In a Codex thread with the integration enabled, call `request_user_input` when you need the answer before proceeding, or `request_user_input_async` when you can keep working. Both tools show the question in the originating session's Inbox. Give each question a clear prompt and concise choices. The async question can be answered after the turn ends. Send sensitive questions through Codex's native secret input.
- Publish a short checklist through Codex's native `update_plan` tool. Each call replaces the list in the Inbox. Mark the current step in progress, update the checklist as work changes, and mark verified work complete.
- Questions and checklists require the corresponding Codex hooks. Default-mode questions may need `features.default_mode_request_user_input`, and checklists may need `tools.update_plan.enabled`. Codex reads those settings when it opens the thread. Check the integration guide if the tool is unavailable.

## Hold edits for one review

Use a queue when related edits in different files should pass checks and review together, such as an implementation and its tests.

1. Run `reviewrabbit queue hold` in the originating Codex or Claude Code session.
2. Propose the edits with the usual native tools. Each queued proposal returns promptly and stays off disk. Build each edit against the live files in the same trusted project and combine multiple changes to the same file into one native edit.
3. Run `reviewrabbit queue status` to check the batch or `reviewrabbit queue cancel` to discard it. Unused queues expire without applying edits.
4. Run `reviewrabbit queue resume` to send the combined diff through lint, language-server checks, and enabled agent reviewers. In blocking mode the batch then waits for your human reviewer's decision. The broker applies the approved batch only while the live baseline still matches.

Codex uses `CODEX_THREAD_ID`. In Claude Code, use `reviewrabbit queue hold --host claude --session <native-session-id>` and pass the same arguments to the other queue commands.

Before resuming, use `reviewrabbit agent note --queue "The second edit adds a regression test for the first."` to share context for the whole batch. Pass the same native identity flags if needed. ReviewRabbit includes the note in the Inbox and the frozen evidence sent to reviewers.

## Explain a change before review

Queue notes for the exact planned Codex patch from the same working directory and agent session. Put the patch in a temporary file outside the checkout or supply it on stdin. Pin notes to the resulting file line numbers.

```sh
reviewrabbit agent note --patch-file /path/to/change.patch --line 42-44 src/file.go \
  "Keep the original value until the replacement is available."
```

Use `--side old` to anchor to removed lines. Omit the file and line for a note about the whole review. Queue additional notes with the same patch input, then submit that patch through native `apply_patch`. ReviewRabbit matches it against the session and file baseline and shares the notes with the Inbox and agent reviewers. A shifted baseline requires preparing and queuing notes for the updated patch.

For an existing review, use `reviewrabbit agent annotate REVIEW_ID` with the current revision and structured comments. Use `reviewrabbit agent submit` for a Markdown attachment or an integration proposal. In a connected Codex session the CLI uses `CODEX_THREAD_ID`. Other native adapters use their own session identity.

## Review a GitHub pull request

Call `reviewrabbit agent submit` with `kind: "github-pr"`, a unique `requestId`, and the current PR `url`. Use the returned file IDs and revisions with `reviewrabbit agent annotate`. Read the imported discussion, review the exact displayed diff, and collect the human's local feedback. Refresh with a new request ID to load newer source or discussion and keep completed decisions for identical changes.

If asked to respond on GitHub, draft the inline comments and an overall comment, approval, or request for changes. Show the exact text and action for approval. Before using `gh` to post, check that the PR still has the reviewed head and revisit changed anchors with the reviewer. Follow the [coworker PR walkthrough](https://github.com/NerdsWhoFish/ReviewRabbit/blob/main/docs/agents.md#review-a-coworkers-github-pr).

## Review a full local change before publishing

When the human asks to review everything before pushing or opening a pull request, run `reviewrabbit agent review-change` from the repository. Pass `--base` with the intended target ref for a stacked or non-default pull request. Share the returned Inbox URL and wait for the reviewer. Run `reviewrabbit agent change-status REVIEW_ID` right before publishing. Proceed only when it reports `readyToPublish: true` and the human has authorized publication. After changes, request a new full-change review.

## Respond to the review

- Native edits pass lint, language-server checks, and enabled agent review before release. Blocking mode then waits for human approval. Follow the tool's verdict and treat any queued edit as absent from disk until its batch has applied.
- Fix blocking findings or address the reviewer's comments, then submit a fresh edit. Refresh your understanding of the files if the baseline changed while you waited. Agent notes are visible to the reviewer, and verdict feedback carries reviewer comments and lint findings.

See the [agent integration guide](https://github.com/NerdsWhoFish/ReviewRabbit/blob/main/docs/agents.md) for hook configuration, command examples, and the local integration contract.
