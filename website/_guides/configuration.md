---
title: Configuration
description: Use YAML to choose trusted worktrees, review modes, tools, and reviewer profiles.
order: 2
---

The global configuration is `~/.config/reviewrabbit/reviewrabbit.yaml` by default. Run `reviewrabbit setup` to create it and `reviewrabbit config check` to validate changes before restarting the server. Use `--config /absolute/path/to/reviewrabbit.yaml` on both the server and agent commands to select a different file.

## Review mode and worktree trust

```yaml
trusted_projects:
  - /absolute/path/to/my-worktree

agent:
  default_mode: blocking

ignored_paths:
  - .local-notes
```

New sessions start in `blocking` or `non-blocking`. Existing sessions keep their selection. Paths in `ignored_paths` cover the specified files or directories and their descendants.

## Project overrides

Authorize the exact project root in both `trusted_projects` and `trusted_project_configs` before using a `.reviewrabbit.yaml` file in that root.

```yaml
trusted_projects: [/absolute/path/to/my-worktree]
trusted_project_configs: [/absolute/path/to/my-worktree]
```

Here is a `.reviewrabbit.yaml` to give one project a different starting mode and ignored paths.

```yaml
agent:
  default_mode: non-blocking
ignored_paths: [.local-notes]
```

Omitted values inherit the global settings. Lists replace the inherited lists, so `[]` clears one. Shared server settings, including the listener, stay in the global file.

## Agent reviewers

Profiles live in an `agent_reviews` list. A new session selects profiles with `enabled: true`. Change the selection for any chat under **Agent reviewers** in the Inbox.

```yaml
agent_reviews:
  - name: regression
    description: Check changed behavior and the tests that cover it.
    enabled: true
    harness: codex
    model: gpt-6.3-sol
    effort: high
    max_turns: 3
    timeout_seconds: 120
    prompt: |
      Look for behavior regressions. Inspect the changed code and tests.
      Cite the affected behavior and explain the smallest relevant fix.
  - name: adr
    description: Check whether the diff follows the project's accepted ADRs.
    enabled: false
    harness: claude
    prompt: |
      Identify accepted ADRs that apply to the changes. Flag concrete
      conflicts and explain which decision governs each one.
```

Choose `codex` or `claude` and a model and effort that your harness supports. Omit `model` and `effort` to use its defaults. The broker uses the signed-in harness and restricts each reviewer to its read-only tools and verdict submission. A reviewer can approve with an optional reason. A denial requires a reason. `max_turns` includes the first attempt, and the timeout is in seconds.

To let a project replace the global profiles, include its exact root in `trusted_agent_review_configs` as well as `trusted_projects` and `trusted_project_configs`. Then set `agent_reviews` in the project's YAML. Set it to `[]` to clear inherited profiles for that project.

## Linters and language servers

Use absolute paths to the executables available on the agent host. For a Go server, point `runtimePaths` at its installed Go toolchain. The following profiles enable Ruff for Python lint and gopls for navigation and diagnostics on Go edits.

```yaml
linters:
  - name: ruff
    command: [/absolute/path/to/ruff, check, --no-cache, --output-format, json]
    files: ['**/*.py']
    scope: files
    rootMarkers: [pyproject.toml, ruff.toml, .ruff.toml]
    format: json
    fields:
      line: location.row
      column: location.column
      path: filename
      rule: code
      message: message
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

On Linux the isolated tool runner requires Bubblewrap. Match only the files you want a tool to check, and grant the smallest needed runtime and cache directories. Required checks fail the edit if a matching tool cannot run.

## Inbox preferences

```yaml
inbox:
  recent_activity_limit: 10
  history_retention_days: 30
  review_sound: true
  wrap_lines: true
  auto_open: true
  theme: dracula
```

Choose `dracula`, `alucard`, or `reviewrabbit` for the built-in palettes. `auto_open` controls the bundled macOS app opening the Inbox for a new edit when no browser is connected.

## Private GitHub pull requests

Sign in to the GitHub CLI on the agent host and allowlist the repositories you want to import. ReviewRabbit uses the signed-in identity for authorized reads.

```yaml
github:
  trusted_repositories:
    - my-team/private-tools
```

[Read the complete configuration reference]({{ site.repository_url }}/blob/main/docs/configuration.md)
