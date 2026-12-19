# Connect coding agents

Build `reviewrabbit`, run `reviewrabbit setup`, add the project root to `trusted_projects`, and start the Inbox before launching an agent. Use the same `--config` option in the server and hooks if you use a custom configuration file. Set the binary path to the absolute path on the agent host.

Activity from the same native Codex or Claude thread stays in one Inbox session when its working directory changes. The activity item shows the other working directory, and the session's review mode and checklist follow the thread.

The `SessionStart` command adds a new or resumed session to the Inbox before its first edit. Use the session menu to choose its review mode. A context compaction leaves the session's visibility alone.

The browser tab alternates between the ReviewRabbit icon and an exclamation mark while a human review is waiting. With reduced motion enabled, it shows a steady exclamation mark. When a required check cannot finish, the Inbox and agent feedback identify the check that failed.

## Codex

Merge the shown entries into the trusted project's `.codex/hooks.json`. Review and trust the new definitions with `/hooks`. Run the native release with `onFailure` support. Start the local Codex app-server daemon with `codex app-server daemon start` for session queueing and resume. Use the same daemon for the Codex client when you want ReviewRabbit to wake idle sessions. Set `agent.codex_socket` if that daemon uses a custom Unix socket.

```json
{
  "hooks": {
    "SessionStart": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex"}]}],
    "SessionEnd": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex", "timeout": 3}]}],
    "PreToolUse": [
      {
        "matcher": "^apply_patch$",
        "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex", "timeout": 86400, "onFailure": "block"}]
      },
      {
        "matcher": "^request_user_input(_async)?$",
        "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex", "timeout": 5}]
      }
    ],
    "PostToolUse": [
      {"matcher": "^apply_patch$", "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex"}]},
      {"matcher": "^update_plan$", "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex", "timeout": 5}]}
    ],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook codex", "timeout": 660}]}]
  }
}
```

ReviewRabbit previews native `apply_patch` input. Denials and lint findings can reach a waiting tool call. Later feedback can be picked up at hook boundaries or sent through the app server to the matching native thread. Delivered means the agent hook acknowledged receipt or the app server accepted the rendered feedback.

Multiple update sections for the same file run in patch order. The Inbox shows one diff from the original file to the final result. If the hook cannot preview an edit, the denial gives the reason. For a context mismatch, reread the file and check later sections against the earlier edits. A broker failure identifies whether session registration or review submission failed. If submission timed out, check the Inbox for the pending review.

The question hook covers both native Codex tools. `request_user_input` waits for a reply in either UI. `request_user_input_async` lets Codex keep working while the question is open in the originating session's Inbox, even after the turn ends. Answer it in either UI. When you answer in ReviewRabbit, it sends the reply to Codex using the original question's identity. If the original turn is still active, Codex accepts the reply in that turn. Otherwise, ReviewRabbit queues the reply in the same thread.

Both tools require a saved thread on the configured app-server daemon. Async questions use the structured question events exposed by Codex 0.177.1. With an older daemon that lacks those events, use the native Codex UI for async questions. Secret questions and threads ReviewRabbit cannot connect to stay in Codex. ReviewRabbit keeps question text and answers out of its database. Codex records replies in its conversation history.

Choose **Dismiss question** to clear a pending question from the Inbox without sending an answer. A question that's still open in Codex remains available there. If the session has already ended, dismissing its last pending item removes the session from the sidebar.

To allow Codex to ask native questions in Default mode, add this feature to the existing `[features]` table in `~/.codex/config.toml`.

```toml
[features]
default_mode_request_user_input = true
```

New Codex threads and threads reopened after unloading pick up this setting. A loaded thread keeps its original setting through a config reload.

Enable Codex's native checklist in `~/.codex/config.toml` for new or reopened threads.

```toml
[tools.update_plan]
enabled = true
```

Each successful `update_plan` call replaces the checklist in that session's Inbox through the `PostToolUse` hook. ReviewRabbit shows the latest checklist while its server is running. Plan mode publishes proposed plan documents through a separate Codex tool.

For global integration, put those hook entries in your user `~/.codex/hooks.json` and trust them in Codex.
Once the global entries are trusted, remove duplicate ReviewRabbit entries from project hook files.
Scope review to explicit paths with `trusted_projects`, or opt in to any Git worktree with `agent.review_git_worktrees: true`.
Set `agent.trust_all_directories: true` to also review edits outside Git from the working directory the hook reports. It includes every Git worktree, so project-scoped checks for a cross-directory edit run in the target's worktree with that worktree's lint configuration.
ReviewRabbit uses the innermost eligible root, and both automatic options default to false.
When a native edit crosses the session's workspace boundary, ReviewRabbit checks each target against the configured review scope and keeps the whole patch in the originating session. The browser snapshot contains only the changed files for cross-directory edits and edits from the home directory. File-scoped checks use the changed files and their lint configuration. Project-scoped checks use separate temporary snapshots for eligible projects. If a required check needs project context outside an eligible project, the edit stops with a check failure. Add the project to `trusted_projects` to provide that context.

ReviewRabbit checks the native thread title in the background after Codex hooks register the session. It uses the same app-server socket and workspace check as idle feedback. If the daemon or thread is unavailable, the last known title stays in the Inbox.

## Claude Code

Merge these entries into the trusted project's `.claude/settings.json`. Use Claude Code 2.1.295 or newer for `onFailure`. The asynchronous hooks wait in the original running session. When feedback becomes available, they return the rendered prompt using Claude's `asyncRewake` mechanism. The next `Stop` re-arms the listener. Claude CLI authentication is required to verify live turns.

```json
{
  "hooks": {
    "SessionStart": [{"hooks": [
      {"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude"},
      {"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook --rewake claude", "asyncRewake": true, "timeout": 86400}
    ]}],
    "SessionEnd": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude", "timeout": 3}]}],
    "PreToolUse": [{
      "matcher": "^(Edit|Write|MultiEdit|NotebookEdit)$",
      "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude", "timeout": 86400, "onFailure": "block"}]
    }, {
      "matcher": "^AskUserQuestion$",
      "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude", "timeout": 1860}]
    }],
    "PostToolUse": [{"matcher": "^(Edit|Write|MultiEdit|NotebookEdit)$", "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude"}]}],
    "PostToolUseFailure": [{"matcher": "^(Edit|Write|MultiEdit|NotebookEdit)$", "hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude"}]}],
    "PostToolBatch": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude", "timeout": 660}]}],
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude"}]}],
    "Stop": [{"hooks": [
      {"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook claude", "timeout": 660},
      {"type": "command", "command": "/absolute/path/to/reviewrabbit agent hook --rewake claude", "asyncRewake": true, "timeout": 86400}
    ]}]
  }
}
```

ReviewRabbit holds `Edit`, `Write`, and `MultiEdit` calls for review. It denies `NotebookEdit` outside ignored paths because Claude Code rewrites the whole notebook and no preview can match those bytes. The denial asks the agent to write the complete notebook with `Write`, which goes through review. Use host sandbox or permission policy to restrict shell and arbitrary MCP writers if edits must always enter ReviewRabbit. Claude Code runs every matching hook for an event in parallel, so no hook order can make ReviewRabbit review an input that another `PreToolUse` hook rewrites with `updatedInput`. Avoid input-rewriting hooks on the edit tools. If one changes the write anyway, the `PostToolUse` hook reports the changed input and which files hold the reviewed content. [Claude Code hook execution](https://code.claude.com/docs/en/hooks#hook-handler-fields) Feedback to a closed Claude session remains available when that session resumes.

ReviewRabbit names a Claude session after its title. Claude Code sends `session_title` through `SessionStart` and `UserPromptSubmit` only for a name you chose with `--name` or `/rename`. Claude records the title it generates only in the transcript, so the `SessionStart`, `UserPromptSubmit`, and `Stop` hooks read the newest title from the last 1 MiB of the file at `transcript_path`, preferring a rename. A generated title first appears when the first turn stops. If no title is found, the last known title stays in place.

The separate `AskUserQuestion` hook holds supported Claude Code questions in the Inbox for up to 30 minutes. You can choose an option, write your own answer, or select **Answer in terminal** to use Claude's native prompt. Multi-select questions and options with previews use the native prompt. An unreachable broker also leaves the native prompt available. Reload the hook configuration after adding this entry and use a broker and hook binary that both support Claude questions. [Claude Code question hook protocol](https://code.claude.com/docs/en/hooks#tools-that-require-user-interaction)

## Pre-write checks and review

In both modes, open the batch in the Inbox as soon as it shows **Queued**. The Inbox advances through **Linting**, **Checking language servers**, and **AI review** as those stages run. Required lint and language-server errors return directly to the coding agent. Enabled reviewers get the frozen unified diff and check findings only after required checks pass.

Codex groups disjoint native edits already arriving for the same turn and scope in a short collection window. Claude Code checks one held edit call at a time. A single multi-file operation can include all the files a coordinated change needs. Custom adapters check each submitted proposal. The checks start as soon as the batch is ready, including when the coding agent keeps working.

You can read the diff and save notes while AI review runs. In non-blocking mode, an agent reviewer denial returns to the coding agent immediately, including notes you already saved. In blocking mode, you decide after the reviewers finish and can request changes using their feedback. Keep the edit `PostToolUse` and `PostToolUseFailure` hooks installed for application reporting. Existing `Stop` hooks can still finish checks for edits released by older brokers. [Pre-write review design](../adr/0013-run-checks-before-native-writes.md)

### Hold edits for one review

Open an explicit queue when changes in several files need to pass review together, such as an implementation and its tests.

1. Run `reviewrabbit queue hold` in the originating Codex or Claude Code session.
2. Propose each edit using the usual native edit tool. The hook returns immediately with a queue confirmation, and the proposed file contents stay off disk. Keep all edits within one trusted project and combine changes to the same file into one native edit. ReviewRabbit rejects overlapping queued paths.
3. Run `reviewrabbit queue status` to check the queue or `reviewrabbit queue cancel` to discard it before resuming. Unused queues expire without applying their edits.
4. Run `reviewrabbit queue resume` to submit the combined diff. ReviewRabbit runs lint, language-server checks, and enabled reviewers, followed by your decision in blocking mode. The approved batch applies only if the live files still match the reviewed baseline.

Codex uses `CODEX_THREAD_ID`. In Claude Code, pass the native session ID, for example `reviewrabbit queue hold --host claude --session <native-session-id>`. Use the same host and session arguments for `status`, `resume`, and `cancel`.

Before resuming, add general context with `reviewrabbit agent note --queue "The implementation and its regression test belong in this batch."` Use the same identity flags in Claude Code. ReviewRabbit attaches the note to the frozen batch and shows it to both the Inbox and enabled agent reviewers.

## Leave time for a blocking review

The examples give the edit `PreToolUse` hook a 24-hour timeout. For an existing installation, set `"timeout": 86400` on that hook in the agent host settings and reload the hook configuration. In Codex, review any updated trust entry with `/hooks`. Keep `"onFailure": "block"` and leave the other hook timeouts short. The timeout belongs to the agent host. A closed client or restarted broker can still end a waiting hook.

While the broker restarts, edit hooks retry for about 30 seconds and honor its `Retry-After` header. If the broker stays unreachable, the edit is denied with a message that ReviewRabbit is restarting or unreachable. Routine broker calls give up after 4 seconds without a reply. Held edits and Claude questions use their own wait limits. [Codex command hooks](https://learn.chatgpt.com/docs/hooks) · [Claude Code hook timeouts](https://code.claude.com/docs/en/hooks#timeouts)

In a pending edit review, save a note and choose **Send to agent** to ask a question. The edit stays pending and the waiting tool invocation ends without applying it, so the agent can respond. A later approval of that review sends feedback to the agent. The agent submits a fresh edit to apply the change.

When an edit hook has ended, an approval without notes stays in the Inbox. The agent can receive a notice through its feedback hook for up to five minutes after the approval. This notice does not wake the agent or enter the Codex turn queue. Approvals with notes, questions, and requests for changes keep their normal feedback delivery.

## Close finished sessions

Add the `SessionEnd` entry shown above to close the session automatically when the agent host emits that event. ReviewRabbit closes the matching thread across its trusted directories. A review awaiting your decision keeps the session selectable until you resolve it. A new review submission brings back a closed session with its previous mode and feedback. `Stop` still handles feedback at the end of each turn.

When Codex runs with `--no-daemon`, quitting the terminal client with Ctrl+C runs its native `SessionEnd` hook. With the shared daemon, a thread can stay active after you disconnect or switch away.

- [Codex `SessionEnd` hook](https://learn.chatgpt.com/docs/hooks#sessionend)
- [Claude Code `SessionEnd` hook](https://code.claude.com/docs/en/hooks#sessionend)

## Review the full change before opening a pull request

When you want a final pass over the branch, ask the agent to run this from the authorized Git worktree.

```sh
reviewrabbit agent review-change
```

The command returns an Inbox link for one review of the current worktree, including committed edits, staged and unstaged edits as they appear on disk, and untracked files allowed by the repository's Git ignore rules. By default, it compares the worktree with the merge base of the local `origin/HEAD`, `origin/main`, or `main` ref. Use `--base REF` for a different target. The command uses local Git state.

Leave inline notes, ask the agent a question, or approve the full change in the Inbox. The review is separate from the live edit hooks and always waits for a human decision. Before publishing, the agent should run `reviewrabbit agent change-status REVIEW_ID` and verify `readyToPublish: true`. That requires approval, matching contents, and a committed change. If the changes no longer match, the agent requests a new review. The commands leave files, commits, remote branches, and pull requests untouched.

The review shows binary changes by byte count and digest, and identifies executable-bit changes. It reports an error if a limit or an unsupported entry prevents collecting the full change.

Full-change reviews also support definitions, references, and other language-server actions using the frozen before and after sources. Configured linters report advisory findings alongside the diff. After a decision, use **Send feedback** to continue the conversation on that revision.

## Set a session's review mode

Set [`agent.default_mode`](configuration.md#default-review-mode) in YAML to choose the starting mode for new sessions.

Run the command from the agent's trusted project with the ReviewRabbit server running.

```sh
reviewrabbit agent mode non-blocking
reviewrabbit agent mode blocking
```

Codex uses `CODEX_THREAD_ID` automatically. For Claude Code, pass the native session ID from the hook as `reviewrabbit agent mode --host claude --session <id> non-blocking`. Custom adapters can use their registered session's `REVIEWRABBIT_AGENT_TOKEN`.

The command prints the selected mode. Native sessions can set it before they appear in the Inbox, including before their first edit. It follows the thread across trusted directories and updates the same setting as the Inbox session menu.

Both modes enforce required checks. Blocking mode also waits for human approval. Each review keeps the mode it had when submitted.

## Name a session

An agent can set its own Inbox name or clear it from its trusted project. Use the same credential as other agent commands.

```sh
reviewrabbit agent name "Inbox layout"
reviewrabbit agent name --clear
```

The Inbox uses an explicit ReviewRabbit name first, then the current native title, then the original registration name. Names are single-line text up to 160 UTF-8 bytes after trimming spaces. Changing a name updates the Inbox immediately without requiring approval or moving any reviews.

## Describe the current work

Give the reviewer a short description of what the session is working on. Run the command again as the focus changes. Keep the task checklist in the agent's native task tool.

```sh
reviewrabbit agent describe "Add retry handling to failed imports"
reviewrabbit agent describe --clear
```

Use the same session credentials as `agent name`. Descriptions appear in the session list and the selected session's Inbox. They follow the thread across trusted directories and accept a single line of up to 240 UTF-8 bytes after trimming spaces.

## Subagent attribution

When a Codex or Claude Code edit hook identifies a subagent, ReviewRabbit shows the author on the review and in the Inbox.
Codex nicknames appear when the configured app server confirms the child thread belongs to the editing session.
Otherwise the label uses the reported role and a short identifier.
This attribution leaves review ownership and feedback with the originating session.

## Annotations and Markdown

Run the CLI from the same trusted project as the originating agent. From a Codex tool call, the CLI can use `CODEX_THREAD_ID`. For other native callers, pass `--host claude --session <native-session-id>` after the subcommand name. The JSON is read from stdin.

To add notes before a native Codex review opens, save the planned `apply_patch` input and queue notes from the same session.

```sh
reviewrabbit agent note --patch-file /path/to/change.patch --line 42-44 src/file.go "Explain the ordering constraint."
```

Send the same patch through the native tool. The notes attach when its review opens. The patch and file baseline must still match. Use `--side old` for a removed line. To add a review-level note, provide only the note text and omit the file and `--line`. Repeat the command to add another note for the same patch. The patch file defaults to stdin, and queued notes expire after 30 minutes.

Queued agent notes stay in the review UI. Verdict feedback carries reviewer comments and lint findings.

```sh
reviewrabbit agent submit <<'JSON'
{"requestId":"plan-1","kind":"markdown","title":"Proposed plan","markdown":"# Plan\nCheck the boundary first.","comments":[{"path":"document.md","side":"new","line":2,"body":"This is the part I would like reviewed."}]}
JSON
```

To comment on a diff, run `reviewrabbit agent annotate <review-id>` with `{"revision":"<revision>","comments":[{"path":"src/file.go","side":"new","line":4,"endLine":6,"body":"This is intentional."}]}`. Set `endLine` to the inclusive last line for a range. Leave it out to comment on just `line`. Omit the path, side, and line for a general comment. Annotations are attributed to the originating agent and return immediately.

## Review a coworker's GitHub PR

Open an existing PR from an authenticated agent session. Use a fresh request ID when you refresh the PR, including when its head is unchanged and you want the latest discussion.
A retry with the same request ID returns the original response without changing the active agent or reviewed revision.

```sh
reviewrabbit agent submit <<'JSON'
{"requestId":"review-pr-42","kind":"github-pr","url":"https://github.com/OWNER/REPO/pull/42"}
JSON
```

The response identifies the `head` and `mergeBase`. Each entry in `files` includes the file's `path`, review `id`, `revision`, and `status`. Entries in `carried` identify completed reviews for identical changes. Open the PR again from a new agent session to continue with unfinished or changed files.
The requesting agent's Inbox shows one row per pull request. Open it to see the next pending file and switch between files using **PR files**. File IDs still work for direct links and annotations.
When all file decisions carry forward, the response includes a `discussionId`. Open the pull request row to read the refreshed discussion.

Choose **Dismiss PR review** to remove the PR from the Inbox. Dismissal preserves completed decisions and sends no feedback. Import the PR with a fresh request ID to review any unfinished files.

1. Read the pinned diff and the imported unresolved threads and PR-wide comments. GitHub comments keep their original author and source link. ReviewRabbit reads the PR and discussion and prepares code tools in the background. Lint findings are advisory.
2. Run `reviewrabbit agent annotate <review-id>` with the returned file revision and the existing comment format to explain a range or leave a general note. Wait for reviewer decisions or claim local feedback from the originating session as appropriate.
   The reviewer can save inline or general notes and choose **Send to agent** while a file is still awaiting review. Treat these notes as questions or feedback to answer in the session. The file stays open for a separate decision.
3. If the reviewer wants to respond on GitHub, show the proposed inline comments, summary, and overall action for approval. Use the local feedback to draft them and avoid repeating existing threads. Match each proposed inline comment to a valid side and line of the pinned GitHub diff. Revisit comments whose anchors no longer match.
4. After explicit approval of the text and action, check the current head with `gh pr view <url> --json headRefOid --jq .headRefOid`. If it differs from the reviewed `head`, refresh the review first. Use `gh` to post only the approved review. ReviewRabbit keeps the decisions local and performs read-only GitHub requests.

For one overall review with inline comments, the approved JSON file contains `commit_id` set to the reviewed head, `body`, `event` (`COMMENT`, `APPROVE`, or `REQUEST_CHANGES`), and optional `comments`. Each inline comment has `path`, `body`, `line`, and `side` (`LEFT` or `RIGHT`). A multiline range also sets `start_line` and `start_side`. See the [GitHub review endpoint](https://docs.github.com/en/rest/pulls/reviews#create-a-review-for-a-pull-request) and [GitHub CLI manual](https://cli.github.com/manual/gh_api).

```sh
gh api --hostname github.com --method POST \
  repos/OWNER/REPO/pulls/42/reviews --input approved-review.json
```

## Local integration contract

Use HTTP over the configured Unix socket, normally `~/.config/reviewrabbit/data/agent.sock`. Generate a private 32–128 character session credential and pass `Authorization: Bearer …`. For CLI use, pass that credential using `REVIEWRABBIT_AGENT_TOKEN`. Retain it across reconnects and give each integration session its own credential. Custom adapters must use their own `agent` names. The `codex` and `claude` names require native hook credentials derived from the host's private integration key.

| POST route under `/agent/v1` | JSON data |
| --- | --- |
| `/sessions` | `agent`, `name`, absolute trusted `root`, `nativeId`, `capabilities`, and optional `nativeTitle` |
| `/session/name` | `{"name":"New name"}` or `{"clear":true}` |
| `/session/description` | `{"description":"Current work"}` or `{"clear":true}` |
| `/session/mode` | `{"mode":"blocking"}` or `{"mode":"non-blocking"}` for the authenticated session |
| `/session/start` | `{}` to show the authenticated session before its first Inbox item |
| `/session/end` | `{}` to close the authenticated session |
| `/reviews` | Unique `requestId` and `kind`. Use `url` for `github-pr`. Use `title`, `files` or `markdown`, and optional `comments` and `subagent` for `edit` or `markdown`. |
| `/reviews/{id}/applied` | `revision` and Boolean `applied`, with optional `files` (each a reviewed `path` and Boolean `applied`) and `inputChanged` when the tool input changed after review. A broker that rejects the optional fields with HTTP 400 receives the two required fields again. |
| `/reviews/{id}/annotations` | `revision` and `comments` |
| `/feedback/claim` | Optional `id`, or `waitSeconds` (up to 30) for the next available delivery |
| `/feedback/{id}/ack` | `state` (`delivered`, `uncertain`, or `failed`) |

Each file has a project-relative `path` and `before` and `after` contents. Use null for the absent side of a new or removed file. An edit submission waits for the verdict. Apply only if the original caller receives `released: true` for the returned `revision`, then report the result. Cancel a waiting request by closing its connection. Repeating a request ID observes its disposition without releasing the operation again. Changing its payload returns HTTP 409.

When reporting file outcomes, include each reviewed path once. The Inbox shows when an edit lacks a confirmation, and a later report can still settle its outcome. An agent API request that reaches a broker during shutdown can receive HTTP 503 with `Retry-After` in seconds. Before the broker accepts connections, the Unix socket can be absent or refuse the connection.

On repeat registration, omit `nativeTitle` if the host did not report its current title. Send an empty string when the host confirms the session has no native title. The initial `name` remains the fallback.

Claim feedback in the originating session. A claim returns `id` and the rendered `text`. Acknowledge only after handing off the text to that session. Keep the acknowledgement ID for retries. A lost confirmation is shown as uncertain and requires reconciliation. An adapter without a wake capability can claim at its supported lifecycle callbacks.
