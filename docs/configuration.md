# Configure ReviewRabbit

Run `reviewrabbit setup` for a starter configuration. Settings are read when the server starts. Prompts are read when an event is delivered, so Markdown edits take effect without restarting the server.

An existing ReviewHatch installation keeps using `~/.config/reviewhatch/reviewhatch.yaml` and the data, prompts, and sockets in that directory until you create a new default configuration. `--config` still selects an explicit path. Trusted projects can keep their existing `.reviewhatch.yaml` files. When both project filenames are present, `.reviewrabbit.yaml` takes precedence.

The `REVIEWRABBIT_PORT` and `REVIEWRABBIT_OTLP_ENDPOINT` environment variables take precedence over the older `REVIEWHATCH_` names. An explicitly empty telemetry endpoint disables export. Existing collector routing continues to use the `reviewhatch` service identity.

## Default review mode

Set the starting mode for new agent sessions in `~/.config/reviewrabbit/reviewrabbit.yaml` or the file passed to `--config`.

```yaml
agent:
  default_mode: non-blocking
```

`blocking` is the default and waits for your decision after required checks and enabled reviewers finish. `non-blocking` releases an edit after [pre-write checks](agents.md#pre-write-checks-and-review) pass and the enabled reviewers finish without denying it.

Run `reviewrabbit config check` and restart ReviewRabbit to apply the setting. Existing sessions keep their saved mode, including when the same native thread opens another trusted directory. Change a session's mode from its Inbox menu or with [`reviewrabbit agent mode`](agents.md#set-a-sessions-review-mode). Each submitted review keeps its original mode.

## Ignore local edit paths

```yaml
ignored_paths:
  - .plannotator
  - ~/.config/superpowers
```

Use paths relative to the project root, absolute paths, or paths beginning with `~/`. Each entry covers that file or directory and its descendants. An edit containing only ignored targets proceeds without a review or lint run. In a mixed edit, only the included targets become review and lint inputs. Project linters can still read existing ignored files for context. A move across the ignore boundary reviews the side that remains in scope.

## Project configuration

Add an authorized project root to `trusted_project_configs` in the global configuration. This grants its project file permission to change review policy and select local tools. Keep this list specific even if you enable broad directory review.

```yaml
trusted_projects: [/home/me/projects/example]
trusted_project_configs: [/home/me/projects/example]
```

In that project's `.reviewrabbit.yaml`, set the values you want to override.

```yaml
agent:
  default_mode: blocking
ignored_paths: [.local-notes]
```

Project files can override `agent.default_mode`, `ignored_paths`, `linters`, `language_servers`, and `inbox.wrap_lines`. Omitted values inherit the global settings. Lists replace the global list when supplied, and `[]` clears the inherited list. Broker settings such as listeners, sockets, and telemetry belong to the global configuration. ReviewRabbit reads project files from the authorized local directories. It uses the operator settings for imported pull requests. Run `reviewrabbit config check` and restart the broker after changing project settings.

## Agent reviewers

Define profiles in the global `reviewrabbit.yaml`. Each profile chooses its harness, optional model and reasoning effort, and review instructions.

```yaml
agent_reviews:
  - name: adversarial
    description: Look for correctness failures, risky assumptions, and regressions.
    enabled: true
    harness: codex
    model: gpt-6.3-astra
    effort: low
    prompt: |
      Find correctness problems and actionable regressions in this change.
      Explain the evidence for any requested changes.
    max_turns: 3
    timeout_seconds: 120
```

Use `codex` or `claude` and a model and effort supported by that harness. Omitting the model or effort leaves the harness default in effect. Names are unique, start with a lowercase letter or digit, and can contain lowercase letters, digits, underscores, and hyphens. ReviewRabbit requires a nonempty prompt and appends instructions for submitting a verdict. `max_turns` includes the first turn and defaults to 3, with a range of 1 to 10. `timeout_seconds` defaults to 120, with a range of 1 to 1800.

Use the optional `description` field for up to 240 bytes of text about the reviewer's purpose. The **Agent reviewers** panel shows the description, harness, and any configured model and effort. Use `prompt` to set the reviewer's instructions.

Set `enabled: true` to select the reviewer when a new chat first registers. Omitting `enabled` or setting it to `false` starts the reviewer off. Existing chats keep their selections when they change directories or the broker reloads.

To let a project define its own profiles, add the same exact authorized root to both global lists.

```yaml
trusted_projects: [/home/me/projects/example]
trusted_project_configs: [/home/me/projects/example]
trusted_agent_review_configs: [/home/me/projects/example]
```

That project's `.reviewrabbit.yaml` can supply an `agent_reviews` list to replace the global profiles. Omit it to inherit them or set `agent_reviews: []` to clear them. A project with only general config trust uses the global reviewer profiles. Run `reviewrabbit config check` and restart the broker after changing the profiles or trusted roots.

### Use reviewers in a chat

1. Open the chat in the Inbox, expand **Agent reviewers**, and select the profiles you want. Toggle changes apply to upcoming batches.
2. Open a review to see each reviewer's progress and verdict. Choose **Skip** to stop waiting for a particular reviewer assignment. Approvals can include a reason. A reviewer requesting changes must provide one.
3. Read the frozen diff and save notes while reviewers work. For a blocking edit, make the final decision after all assignments settle. For a non-blocking edit, a denial rejects the proposed write and returns the reviewer feedback and any saved notes to the coding agent immediately.

In both modes reviewers get the unified diff and check findings only after required lint and language-server checks pass. Language servers that support pull diagnostics must return a full report. Push-only servers have a brief window to publish diagnostics for the edited files, and silence is recorded as diagnostics unavailable. An error diagnostic for an edited file stops the pipeline.

Each enabled profile starts a separate reviewer session for that chat on its first batch. Later batches from the same working directory reuse the session while the broker is running. Moving to a different working directory starts a fresh reviewer session with the correct project scope. Reviewers work in parallel across profiles, and a single reviewer handles its batches in order. ReviewRabbit prompts again if a turn ends without a verdict. The assignment becomes **Skipped** after its turn limit, deadline, or a harness failure. Skipping lets the review continue through its usual workflow.

Install the configured harness on the broker's `PATH` and sign in as usual. Codex needs app-server support for isolated dynamic tools. Claude Code needs its restricted invocation flags. An unsupported harness is recorded as skipped.

ReviewRabbit sets each reviewer's available tools. Codex can inspect frozen evidence and read or list files under the trusted project root using broker tools. Claude Code has its restricted read, search, and web tools. Reviewers have no shell, editing tools, inherited custom MCP tools, or bypass permissions.

Harness administrators can enforce managed policy independently of the reviewer's tool list. ReviewRabbit skips Claude assignments when it finds locally managed hooks, enabled plugins, MCP servers, or a policy helper. It also stops the session if Claude reports a running hook or advertises unexpected tools. Server-managed policy can apply inside the harness before an event arrives, so use reviewers only on hosts and accounts whose administrators you trust.

ReviewRabbit asks for a verdict scoped to the assignment and revision using the same contract as `reviewrabbit reviewer ASSIGNMENT_ID --approve [--reason TEXT]` or `reviewrabbit reviewer ASSIGNMENT_ID --deny --reason TEXT`. The broker passes assignment credentials through the integration. An assignment ID by itself cannot submit a verdict.

## Browser listener

ReviewRabbit listens on `127.0.0.1:41871` by default. Set [`listen.address`](remote-access.md#direct-http-on-a-trusted-lan) to a private IP or `0.0.0.0` to opt into direct LAN access. Use `listen.port` to change the port. `REVIEWRABBIT_PORT` overrides the configured port, and `0` lets the OS pick an available port.

## Inbox

```yaml
inbox:
  recent_activity_limit: 10
  history_retention_days: 30
  review_sound: true
  wrap_lines: true
  auto_open: true
  theme: dracula
```

Recent activity shows each session's newest 10 completed or asynchronous items by default, including lint rejections and failed checks. Use a value from 0 to 1000. Zero hides recent activity. Edits appear after linting finishes. Pending human reviews stay visible, and older review links still open until history retention removes them.

ReviewRabbit keeps finished reviews for `history_retention_days`, 30 by default, measured from each review's last update. It prunes at startup and hourly. Reviews awaiting a decision, released edits, reviews with feedback the agent has not received, and GitHub pull request files are never pruned. Use a value from 0 to 3650. Zero keeps history forever. See [ADR 0009](../adr/0009-bound-review-history.md).

Closing a session from its menu or with a [`SessionEnd` hook](agents.md#close-finished-sessions) hides its recent activity. The session remains selectable while it has a review awaiting a decision. A new review submission brings the session back. The session keeps its name, review history, and feedback.

A blocking review that passed its checks stays in the Inbox if the waiting hook ends, including when Codex reaches the configured hook timeout. The Inbox shows **Hook ended** and keeps your current review and notes. Send approval or request changes to deliver your decision and inline comments to the original agent. A late approval records the decision as feedback. The agent must submit a fresh edit through its normal review gate to make the change. When the same session retries the same edit with matching before and after contents, ReviewRabbit brings the old reviewer and agent annotations into the fresh review.

Codex and Claude Code sessions appear when their `SessionStart` hook runs. Use the session menu to choose its review mode before the first edit. Adapters can report a session start or submit an Inbox item to make the session visible.
On macOS the bundled app opens the local Inbox for a new edit when no browser is connected.
Set `inbox.auto_open: false` to turn this off.

The Inbox plays a chime for newly waiting human reviews after you interact with the page and the browser permits audio. Existing pending reviews stay silent when opening or refreshing the Inbox. Set `inbox.review_sound: false` to turn off the chime.

Use **Wrap lines** in a review to toggle wrapping for the current browser tab. Set `inbox.wrap_lines: false` to start with horizontal scrolling.

The built-in themes are `dracula` (default), `alucard` (light), and `reviewrabbit` (green). The previous `reviewhatch` theme key uses the same green palette. Custom themes inherit from one of these palettes. Set `inbox.theme` to the custom name and override any colors you need. [Dracula theme specification](https://draculatheme.com/spec)

```yaml
inbox:
  theme: night-shift
  themes:
    night-shift:
      base: dracula
      colors:
        background: '#161824'
        surface: '#1e2030'
        accent: '#8be9fd'
        keyword: '#ff79c6'
```

Palette keys are `background`, `foreground`, `muted`, `surface`, `header`, `sidebar`, `raised`, `accent`, `accent_text`, `selection`, `warning`, `error`, and `success`. Syntax keys are `comment`, `keyword`, `string`, `number`, `function`, `type`, `property`, `operator`, `punctuation`, and `tag`. Quote six-digit hex colors to keep YAML from reading them as comments.

## Prompts

Files in `~/.config/reviewrabbit/prompts/` use Go text templates.

| File | Event | Event variables |
| --- | --- | --- |
| `request-changes.md` | Reviewer asks for changes before release | `.Comments`, `.Message` |
| `review-feedback.md` | Reviewer sends PR notes or a local file decision, leaves feedback on a released edit or Markdown, or approves after the waiting hook ends | `.Comments`, `.Message` |
| `approve-with-notes.md` | Reviewer approves an edit with comments | `.Comments`, `.Message` |
| `linter-issue.md` | A required check reports blocking findings | `.Findings`, `.Message` |
| `operational-message.md` | A review cannot proceed, such as a stale baseline or unavailable tool | `.Message` |
| `wake.md` | Codex app server gets feedback it can queue and resume for | `.DeliveryID`, `.Feedback` |

Except for the wake template, templates also have `.SessionID`, `.ReviewID`, `.Revision`, and `.DeliveryID`. Comment fields are `Path`, `Side`, `Line`, `EndLine`, and `Text`. Finding fields are `Linter`, `File`, `Line`, `Column`, `Rule`, `Severity`, and `Message`. Use `{{range .Findings}}` to emit one entry per finding.

Feedback stays pending if its template is missing or invalid. Restore or fix the file to make that feedback available to the original session. Run `reviewrabbit setup` to recreate missing defaults.

Keep `{{.Feedback}}` in `wake.md`. It contains the rendered event template for the original review.

## GitHub pull requests

ReviewRabbit can import public PRs over GitHub's read APIs. It uses the host's signed-in GitHub CLI account for authenticated reads, including unresolved review threads. For private PRs, list the exact repositories the host may import, and grant its GitHub identity read access to them.

```yaml
github:
  trusted_repositories:
    - my-team/private-tools
```

Private and internal repositories are matched by owner and name without regard to case. For a PR from a separate private fork, allow both the private base repository and the private fork. The allowlist defaults to empty and also controls access to stored reviews and feedback. PR reviews show a notice when GitHub discussion could not be refreshed.

Local per-file review progress is checkpointed to `~/.config/reviewrabbit/github/{org}/{repo}/{pr}.JSON` by default. A custom configuration keeps the `github` directory beside that configuration file. Reopening an identical file change keeps its completed decision across agent sessions. The checkpoint records revision, file identity, and disposition. The private review database retains decisions and comments.

PR navigation and linting use separately bounded source snapshots for the merge base and head. Each archive can be up to 128 MiB compressed and 256 MiB expanded. Lint findings on reviewed files appear inline when they include a line and remain advisory.

## Linters and language servers

Each binary path is absolute. Configure one profile per tool and give it the narrow runtime paths it needs. ReviewRabbit runs tools against frozen revisions with a restricted network and filesystem. It blocks edits when a matching required lint profile cannot run. The macOS runner uses Sandbox, and the Linux runner requires Bubblewrap.

Runtime and cache directories must point to specific tool installations or caches. Broad grants such as another user's home, credential directories, and the broker's snapshot storage are rejected. Tools inherit a 1 GiB limit per file and cannot generate core dumps. On Linux, Bubblewrap isolates tool processes in a PID namespace. On macOS, timeout cleanup stops the tool's process group, so configure tools that keep their child processes in that group.

These profiles use Ruff to gate Python edits and gopls to navigate Go files. Use the binary and toolchain paths from the host that runs ReviewRabbit.

```yaml
trusted_projects:
  - /absolute/path/to/my-worktree

linters:
  - name: ruff
    command: [/absolute/path/to/ruff, check, --no-cache, --output-format, json]
    files: ['**/*.py']
    scope: files
    rootMarkers: [pyproject.toml, ruff.toml, .ruff.toml]
    format: json
    fields: {line: location.row, column: location.column, path: filename, rule: code, message: message}
    findingExitCodes: [1]
    timeoutSeconds: 20

language_servers:
  - name: gopls
    command: [/absolute/path/to/gopls]
    files: ['**/*.go']
    languageId: go
    rootMarkers: [go.work, go.mod]
    runtimePaths: [/absolute/path/to/go/toolchain]
    timeoutSeconds: 30
```

For lint, `rootMarkers` and `configFiles` select the closest matching directory in the frozen project for each changed file. The executable can discover its native configuration from that directory. File-scoped profiles append the relative changed paths unless the command includes `{files}`. Project-scoped profiles run once per matched root. The supported output formats are `json`, `eslint`, `sarif`, `paths`, and `locations`. Custom JSON can declare `findingsPath` and a map from ReviewRabbit fields to dotted JSON paths.

The default blocking severities are `error` and `fatal`. Use `blockingSeverities` to change which standard severities block. Unknown severities also block by default. To report a tool-specific severity without blocking, list it in `nonBlockingSeverities`. For example, a tool that emits `low`, `medium`, and `high` can use `nonBlockingSeverities: [low, medium]` to block on `high`. SARIF findings without a level use the rule's default level when provided.

File-scoped checks use changed files and the declared lint configuration. For project-scoped checks, `contextFiles` adds required paths or globs relative to each matched root. Declare an ignored input by its exact relative path to include it. Normal Git ignore rules apply to discovered files, while tracked files remain eligible. Proposed paths remain part of the review even when ignored.

When an edit touches a checked-out Git submodule, project checks and navigation use that submodule's working files and ignore rules. Paths stay relative to the review workspace. ReviewRabbit does not initialize submodules or fetch their contents.

A required project-scoped check fails if its snapshot omits discovered links or unreadable files. It also fails if discovered files exceed snapshot limits, except for optional assets in a profile that declares `contextFiles`. Required files always have to fit within the limits. Navigation can return a context-limit message when it cannot resolve a result from the captured source.

For language servers, ReviewRabbit selects the first enabled matching profile. Use `disabled: true` to turn one off or move a replacement above it. Results are bound to the selected revision and side. Rename and fixes are previews. If a tool needs dependencies or build artifacts, provision them on the agent host and list the narrow read-only directories that tool needs.

Edit and pull request reviews keep a language server warm across requests for the same snapshot side, project root, and profile. The broker runs up to two of these sessions and stops an idle session after two minutes. On a cold session, the first lookup may wait for the server to load the project. Language-server sessions have their own capacity so they can stay warm while required lint checks run.

### Go and OpenTofu

Set `goModuleCache` on a Go linter or language-server profile to use an existing Go module cache read-only.
Keep the Go toolchain directory and its `bin` directory in `runtimePaths` so the tool can find Go and its standard library.
The sandbox serves cached modules with network access disabled.

For Go 1.24 or newer, set `goBuildCache` on a Go linter or language-server profile in the operator configuration to use an existing, trusted Go build cache. On the broker host, `go env GOCACHE` prints its path. The sandbox reads existing artifacts directly and stores new artifacts in private scratch for the invocation or language-server session. A missing or empty seed falls back to the ordinary sandbox cache.

Required checks on native edits also keep a cache for each project and linter profile under `tool-cache` in the data directory. The tool sees it as `GOLANGCI_LINT_CACHE`, plus a Go build cache built with `GOFLAGS=-trimpath`. A check uses it when it lints the live workspace or a proposal that changes only files matching the profile's `files`. A pending change to anything else, including a file in `configFiles`, keeps a private cache. Such a change could load a plugin that writes misleading entries. Pull request reviews always keep private caches. These checks skip the `goBuildCache` seed. The first check in a project starts cold, and the Go build cache for a large project can take several gigabytes. Entries unused for five days are trimmed, and project caches unused for 14 days are removed.

Language servers for edit and local-change reviews keep their own project cache, holding `GOPLSCACHE` and a Go build cache. The before side always uses it. The after side uses it when every changed file matches the profile's `files`. A configured `goBuildCache` seed still serves reads first. Pull request reviews keep private caches. The same five-day and 14-day cleanup applies, including gopls files. [Project cache design](../adr/0011-persist-project-tool-caches-for-trusted-inputs.md)

If a profile's `files` globs match files its tool executes, such as `eslint.config.js`, list those files in `configFiles`.

To check OpenTofu formatting, use `tofu fmt -check -no-color` with `scope: files`, `format: paths`, and `findingExitCodes: [3]`.
The paths format reads one unformatted filename per line.
Use native extensions such as `.tf`, `.tofu`, and `.tfvars` for this check.
