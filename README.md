# ReviewHatch

ReviewHatch puts coding-agent edits, Markdown submissions, and review history in one Inbox. Review diffs line by line, run required lint checks before writes, and send feedback to the agent session that proposed the change.

By default, an integrated edit waits for lint and human approval. You can switch a session to non-blocking in the Inbox. The edit still waits for lint to pass, and you can send it feedback afterward.

## Setup

Install [mise](https://mise.jdx.dev/getting-started.html), then run these commands from the repository root.

```sh
mise install
mise run setup
mise run build
./bin/reviewhatch setup
```

Project dependencies are pinned in `mise.toml` and the package manifests. The CLI setup creates `~/.config/reviewhatch/reviewhatch.yaml` and editable Markdown templates in `~/.config/reviewhatch/prompts/`. Repeating setup preserves existing files.

Add the absolute checkout paths you want to review to `trusted_projects`, start `./bin/reviewhatch`, and open <http://127.0.0.1:41871>. Add each worktree you use for agent sessions. Use `reviewhatch --config /path/to/reviewhatch.yaml` to select a different configuration directory, and `reviewhatch config check` to validate the YAML.

- [Install agent hooks and use the local integration API](docs/agents.md)
- [Configure prompts, lint, and language servers](docs/configuration.md)
- [Access the Inbox remotely through HTTPS](docs/remote-access.md)

## Development

Run `mise run dev-server` and `mise run dev-web` in separate terminals.
Open <http://127.0.0.1:5173> to use the Inbox.
Vite forwards `/api/` to the Go server on port 41871.
If that port is occupied, set the same `REVIEWHATCH_PORT` in both terminals.

## Build and test

```sh
mise run test
mise run build
./bin/reviewhatch
```

Run `mise run lint-markdown` to check the Markdown files on their own.

The test task runs without a generated frontend bundle.
The build embeds the compiled UI in `bin/reviewhatch`, which serves the browser and API on <http://127.0.0.1:41871>.
The executable runs from any directory without a frontend toolchain.
`REVIEWHATCH_PORT` changes the port, and `0` lets the OS choose an available one.
The startup log reports the actual URL.

## Releasing

In GitHub Actions, open **Release**, choose **Run workflow** from `main`, and select `bug` (patch), `minor`, or `major`.
The workflow runs project tests, then Quill runs a GoReleaser snapshot before pushing a version tag.
The [GitHub release](https://github.com/NerdsWhoFish/ReviewHatch/releases) includes archives for macOS and Linux on amd64 and arm64 and a SHA-256 checksum file.
Each executable includes the Inbox UI and reports its version with `reviewhatch --version`.

GoReleaser updates the `reviewhatch` cask in [NerdsWhoFish/homebrew-tap](https://github.com/NerdsWhoFish/homebrew-tap).
The release workflow needs `TAP_APP_ID` and `TAP_APP_PRIVATE_KEY` as Actions secrets for the GitHub App installed on that tap.
After the first release, install it with `brew install nerdswhofish/tap/reviewhatch`.

## Diagnostics

Structured logs go to stderr, with trace and span IDs on request records.
Set `REVIEWHATCH_OTLP_ENDPOINT` to the base URL of your OTLP/HTTP collector to export traces, logs, and HTTP request duration metrics.
For example, a local collector can listen at `http://127.0.0.1:4318`.
Leave it unset to run without exporting telemetry.
Request attributes use route templates and omit bodies, query strings, headers, and baggage values.

Browser telemetry is off by default. To enable it, set `telemetry.browser_endpoint` to the approved `/collect/<id>` relay endpoint and `telemetry.browser_origin` to the enrolled origin. The server relays a bounded set of lifecycle events, measurements, and error classifications. The browser uses a same-origin route.
