# Proposal

## Why

ReviewHatch can serve a local application today.
The next change gives a developer one place to review work from several agents and sends decisions back without manual follow-up.

## What Changes

- Give each agent session its own space in one Inbox, with multi-file diffs, inline comments, and non-blocking agent annotations.
- Hold agent edits by default until lint and human review pass. In non-blocking mode, lint still runs and can reject the edit, while human review happens at the reviewer's discretion.
- Automatically deliver lint and review feedback to the originating agent in both modes through a documented hook and delivery contract.
- Render every ReviewHatch-authored agent prompt from an editable Markdown template in `~/.config/reviewhatch/prompts/`.
- Add configurable lint and language-server profiles in `~/.config/reviewhatch/reviewhatch.yaml`. Reuse trusted project lint configuration when available and expose language navigation in the reviewed revision.
- Give phone and desktop browsers feature parity on the same local or authenticated remote Inbox. Each remote agent host serves its own Inbox.
- Adopt `github.com/urfave/cli/v3` for the command-line interface. The stable release verified during planning was `v3.14.0`. [urfave/cli releases](https://github.com/urfave/cli/releases/tag/v3.14.0)

## Capabilities

### New Capabilities

- `agent-review-exchange` covers eligible edit intake, pre-write decisions, both review modes, and automatic feedback delivery.
- `review-inbox` covers session spaces, diff review, annotations, history, and mobile and desktop parity.
- `prompt-library` covers the editable source and variable contract for every outgoing prompt.
- `linter-integration` covers configured linters, project discovery, validation, and findings.
- `language-server-navigation` covers configurable code intelligence against a review revision.
- `remote-review-access` covers authenticated browser access to one agent host.
- `reviewhatch-cli` covers CLI configuration, startup, and documented integration tooling.

### Modified Capabilities

## Impact

Adds persisted agent sessions and review items, a browser Inbox, a host-side tool runner, and configuration and integration commands.
The foundation's bare command, loopback listener, embedded frontend, and health endpoint remain available.
