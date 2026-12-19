# ReviewRabbit

ReviewRabbit gives you one Inbox for the coding agents running on a machine. When an agent proposes an edit, its tool waits while ReviewRabbit checks the proposed files. Open the diff, inspect a symbol, and approve the write or send changes back to the session that proposed it.

Both modes hold proposed edits for lint, configured language servers, and enabled agent reviewers. Blocking sessions give you the final decision. The Inbox shows each stage and keeps the exact revision available for feedback.

[ReviewRabbit website and documentation](https://reviewrabbit.dev)

## Setup

Install the [release archive](https://github.com/NerdsWhoFish/ReviewRabbit/releases) for your platform or use Homebrew.

```sh
brew install --cask nerdswhofish/tap/reviewrabbit
reviewrabbit setup
```

To build from source, install [mise](https://mise.jdx.dev/getting-started.html) and run these commands from the repository root.

```sh
mise install
mise run setup
mise run build
./bin/reviewrabbit setup
```

Project dependencies are pinned in `mise.toml` and the package manifests. The CLI setup creates `~/.config/reviewrabbit/reviewrabbit.yaml` and editable Markdown templates in `~/.config/reviewrabbit/prompts/`. Repeating setup preserves existing files.

1. Add the absolute path of each checkout or worktree to `trusted_projects` in the YAML. The starter configuration has empty lint and language-server lists. Add profiles for the tools installed on your host. Linux tool isolation requires Bubblewrap. [Configuration and sample profiles](docs/configuration.md)
2. Run `reviewrabbit config check`, start `reviewrabbit`, and open <http://127.0.0.1:41871>. Use `./bin/reviewrabbit` for a source build. To use a different YAML file, pass `--config /absolute/path/to/reviewrabbit.yaml` to both the server and its agent commands.
3. Install the hooks for your agent with the absolute path to the built executable. Start a session in a trusted checkout and ask it to make a small edit using its native file tool. Its first review appears in the Inbox. [Hook installation](docs/agents.md)

If you review changes to ReviewRabbit itself, point the hooks at a stable installed executable. ReviewRabbit honors Git ignore rules when discovering unchanged context. Unrelated oversized files stay out of snapshots, while required snapshot inputs still have an 8 MiB per-file limit.

## What you can review

| In the Inbox | What you can do |
| --- | --- |
| Agent sessions | Select an agent to see its waiting reviews and recent activity. Follow a review from **Needs review** to **Released** (the host may write) and **Applied** (the host confirmed the write). Switch modes or close a session from its menu. Configured session-end hooks close sessions automatically. A new submission brings a closed session back. |
| Review mode at startup | Set `agent.default_mode` to `blocking` or `non-blocking` in `reviewrabbit.yaml`. New sessions pick up the setting after ReviewRabbit restarts. [Default review mode](docs/configuration.md#default-review-mode) |
| Session identity | Use the provider mark, name and subagent attribution to identify a proposal. Run `reviewrabbit agent name "Inbox layout"` from the originating session to override its native title, or `reviewrabbit agent name --clear` to restore the title or registration name. Feedback follows the session even when two agents use the same name. |
| Diffs and comments | Follow multi-file changes with syntax highlighting and expandable context. Choose a file in the desktop tree or the phone's sticky picker. Use the line gutter to attach a comment to either side, drag a range in one hunk, or choose its end line with the keyboard or touch. A range note appears below its last line. Select its line reference to highlight the full range. Add a general note for the revision. Drafts survive a refresh in the same browser tab. |
| Agent notes and Markdown | Agents can attach comments to a submitted revision, annotate it later, or submit a Markdown document for asynchronous feedback. Codex can queue notes for the exact patch before review opens. Its notes carry the provider mark. Verdicts return your comments and lint findings to the agent. [Commands and examples](docs/agents.md#annotations-and-markdown) |
| Agent reviewers | Enable configured read-only Codex or Claude reviewers for a chat. Check their verdicts or skip a reviewer from the review. Blocking edits wait for reviewer results and your decision. Non-blocking edits keep their usual release flow, with reviewer denials delivered as feedback. [Reviewer profiles and controls](docs/configuration.md#agent-reviewers) |
| Required checks | Run file- or project-scoped linters on the frozen proposal. Findings appear on the proposed line when possible, with file or review summaries for other findings. A blocking finding, a failed required check, or a stale baseline prevents release. |
| Code navigation | Select a symbol on either diff side to inspect its type or find definitions, type definitions, implementations and references. The selected file's outline starts open and shows symbols with their line numbers. Preview a rename or a fix offered on a line. Results use the selected revision, and available actions depend on the configured language server. |
| Native Codex tasks and questions | Follow the session's latest checklist as steps move from pending to in progress to completed. Answer blocking and async questions from the Inbox or Codex. Async questions stay open after the agent's turn ends. Replies submitted in the Inbox are briefly visible in Recent activity. ReviewRabbit keeps question and answer text in memory. |

One agent host serves one Inbox on loopback by default. To open it from a phone or another computer, configure direct HTTP on a trusted LAN or use an authenticated HTTPS reverse proxy. Desktop and phone browsers receive live updates over the same event stream. [Remote access](docs/remote-access.md)

Select **Notifications** in the Inbox header and allow notifications in your browser. When the open Inbox is out of focus, a supported desktop browser can show a generic alert for new reviews or questions. Click the alert to focus the Inbox. The preference is saved in that browser for the Inbox address. Notifications require a secure address such as loopback HTTP or HTTPS. Plain HTTP over the LAN still supports live updates. Keep the Inbox open to receive alerts. Mobile browsers may require a different notification mechanism.

Linters and language servers run with time and output limits and restricted filesystem and network access. Their temporary files share the host's available disk space. ReviewRabbit sets no aggregate quota on that scratch storage.

You can configure the history length, review chime, macOS auto-open behavior, and theme in YAML. Choose Dracula, Alucard, ReviewRabbit green, or a custom palette. The server reads YAML at startup and reads editable Markdown prompt templates at feedback delivery. [Settings and prompt variables](docs/configuration.md)

For agents that load project skills, invoke `$reviewrabbit` from this checkout to use its review workflow. To install it elsewhere, copy `.agents/skills/reviewrabbit` from the checkout or release archive into the host's configured skills directory. [ReviewRabbit skill](.agents/skills/reviewrabbit/SKILL.md)

## Agent integrations

| Host | Integrated tools and delivery |
| --- | --- |
| Codex | The native `apply_patch` hook holds a proposed edit. Its waiting call can receive a denial or lint findings. Use the same local app-server daemon for Codex and ReviewRabbit to deliver later feedback to an idle thread and relay native questions for saved threads. Secret questions stay in Codex. Enable `tools.update_plan.enabled` for checklists and `features.default_mode_request_user_input` for Default-mode questions, then start a new thread or unload and reopen the existing one. [Codex setup](docs/agents.md#codex) |
| Claude Code | Hooks for `Edit`, `Write` and `MultiEdit` can hold writes. `NotebookEdit` is denied so notebooks change only through a reviewed `Write`. The session's `asyncRewake` hook can receive later feedback, and a closed session can collect it when resumed. Use Claude Code 2.1.295 or later for `onFailure`. The project verification exercised hook fixtures. A live signed-in Claude session is still needed to confirm idle delivery end to end. [Claude setup](docs/agents.md#claude-code) |
| Other hosts | An adapter can register a session, submit Markdown or edit proposals, report a write, annotate a revision, and claim and acknowledge feedback over the private agent socket. Each session has a separate credential. Automatic wake depends on the adapter. [Local integration contract](docs/agents.md#local-integration-contract) |

Hooks cover the native tools listed above. Use the host's permission policy to restrict other writers, including shell commands and MCP tools, when every write needs review. Global hooks can review explicit trusted roots, all Git worktrees, or all working directories according to operator settings. A native patch spanning trusted directories stays together in its originating session. The review snapshot then contains only the changed files, which limits navigation into unchanged files. Required lint runs against each eligible project with its proposed changes. A check that needs unavailable project context blocks the write. [Scope and hook ordering](docs/agents.md)

## One-on-one acceptance walkthrough

Use a disposable trusted checkout. One person drives a saved Codex session with the hooks above. The other opens its Inbox and a terminal in the same checkout to check what reached disk. Put `reviewrabbit` on the agent's PATH or substitute the absolute binary path in the commands below. Configure the example Ruff and gopls profiles with the host's actual executable paths, the Go toolchain and its `bin` directory. Apply YAML changes before starting the session. [Example profiles](docs/configuration.md#linters-and-language-servers)

1. **Find the session and answer it.** Ask Codex to call `update_plan` with two steps and ask a native multiple-choice question. Open its named session, check the **Tasks** list, pick an answer, then choose **Send answers**. Have the agent repeat the choice and mark the first task complete. Both people should see those changes in the same session.
2. **Hold a multi-file patch with a note.** Initialize the empty checkout with `go mod init example.com/reviewdemo`. Ask Codex to propose a function in `value.go` and call it from `use.go`. Have it save the native patch outside the checkout, run `reviewrabbit agent note --patch-file /path/to/change.patch --line 3 use.go "Check the call site."` with the actual call-site line, and submit the identical patch using native `apply_patch`. The reviewer should see both files and the agent note before approval. Run `git status --short -- value.go use.go` while the tool is waiting. Neither new file should exist yet.
3. **Inspect the code.** Select the call in `use.go`, choose **Go to definition**, and verify the target in `value.go`. Use the navigation checks below for single and multiple targets, source previews and actions. Try **Preview rename** with a new name and confirm the checkout still contains the original bytes.
4. **Request a revision and approve it.** Drag a reviewer comment across two lines, save it, then choose **Request changes**. Verify the agent receives your comment and the original patch stays off disk. Have it submit a revised patch. Add a general note, choose **Approve with notes**, then verify **Applied**, the revised files on disk and the note in the originating session.
5. **Exercise lint in both modes.** With the sample Ruff profile active, have the agent propose `lint_example.py` containing only `import os`. Expect **Lint rejected**, an inline `F401` finding, and no new file. Switch the session to **Non-blocking** and repeat. Then propose `print("ok")` in that file. It should reach **Applied** without a human verdict.
6. **Send feedback after the write.** Let the agent turn finish. Reopen the applied review from **Recent activity**, add a line comment, and choose **Send feedback**. Check the feedback state in the review and the actual comment in the original thread. Have the agent submit the [sample Markdown plan](docs/agents.md#annotations-and-markdown), leave a comment on it, and confirm that text reaches the same session.
7. **Repeat on a phone.** Open the authenticated HTTPS URL, use **Show reviews for** to select the session, and return it to **Blocking** from its actions menu. Ask for another two-file edit. Switch files with the picker, save a range comment, refresh the same tab, and verify the draft before approving. Close the session, then submit another review and check that its sidebar entry returns. [Remote setup](docs/remote-access.md)

For a separate tool-failure test, add a file-scoped lint profile for `**/*.rhcheck` to a disposable server configuration, with `command: [/usr/bin/false]`, `format: paths` and `findingExitCodes: [3]`. Restart that test server and propose `example.rhcheck`. Exit code 1 should produce **Check failed** and no file.

### Navigation acceptance checks

Use these checks during the held Go review. The available operations depend on the server, file and selected line. For the unchanged-file case, include an existing helper in the module before the proposal and call it from a changed file.

- **One target.** Follow the call to its definition. Verify that one result jumps straight to the correct file and line. From a symbol with several references or implementations, verify that you can read the choices and select the intended target.
- **Changed-file outline.** Check that the selected file's outline is open. Select a function or a nested field and check its highlighted line. Follow a symbol on an old-side line and one on a new-side line. Each result should reflect that side's source.
- **Source outside the diff.** Jump to the unchanged helper. Check that the preview shows readable source and the destination line. Pin that preview and follow a target in a different unchanged file. Both tabs should stay open in this review. Close the previews and check your place and draft in the diff.
- **Actions and previews.** With a fixture for which your language server offers a fix, look for the code-action control in the right rail of the affected line. Check a line with no available action. Preview the fix and a rename, read the affected files and changes, and verify that neither preview writes to the checkout.
- **Slow server.** With a disposable profile and a small `timeoutSeconds`, exercise a server that exceeds the limit. Confirm the request ends, the review remains usable, and another navigation request works after restoring the profile.

## Development

Run `mise run dev-server` and `mise run dev-web` in separate terminals.
Open <http://127.0.0.1:5173> to use the Inbox.
Vite forwards `/api/` to the Go server on port 41871.
If that port is occupied, set the same `REVIEWRABBIT_PORT` in both terminals.

## Build and test

```sh
mise run test
mise run build
./bin/reviewrabbit
```

Run `mise run lint-markdown` to check the Markdown files on their own.

The test task runs without a generated frontend bundle.
The build embeds the compiled UI in `bin/reviewrabbit`, which serves the browser and API on <http://127.0.0.1:41871>.
The executable runs from any directory without a frontend toolchain.
`REVIEWRABBIT_PORT` changes the port, and `0` lets the OS choose an available one.
The startup log reports the actual URL.

## Releasing

In GitHub Actions, open **Release**, choose **Run workflow** from `main`, and select `bug` (patch), `minor`, or `major`.
The workflow runs project tests, then Quill runs a GoReleaser snapshot before pushing a version tag.
The [GitHub release](https://github.com/NerdsWhoFish/ReviewRabbit/releases) includes archives for macOS and Linux on amd64 and arm64 and a SHA-256 checksum file.
Each executable includes the Inbox UI and reports its version with `reviewrabbit --version`.

GoReleaser updates the `reviewrabbit` cask in [NerdsWhoFish/homebrew-tap](https://github.com/NerdsWhoFish/homebrew-tap).
The release workflow needs `TAP_APP_ID` and `TAP_APP_PRIVATE_KEY` as Actions secrets for the GitHub App installed on that tap.
For a new installation, run `brew install nerdswhofish/tap/reviewrabbit`.

## Diagnostics

Structured logs go to stderr, with trace and span IDs on request records.
Set `REVIEWRABBIT_OTLP_ENDPOINT` to the base URL of your OTLP/HTTP collector to export traces, logs, and HTTP request duration metrics.
For example, a local collector can listen at `http://127.0.0.1:4318`.
Leave it unset to run without exporting telemetry.
Request attributes use route templates and omit bodies, query strings, headers, and baggage values.

Browser telemetry is off by default. To enable it, set `telemetry.browser_endpoint` to the approved `/collect/<id>` relay endpoint and `telemetry.browser_origin` to the enrolled origin. The server relays a bounded set of lifecycle events, measurements, and error classifications. The browser uses a same-origin route.
