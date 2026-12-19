---
title: Connect agents
description: Install native hooks for Codex or Claude Code on the ReviewRabbit host.
order: 1
---

Run `command -v reviewrabbit` on the agent host to get the executable path. Replace `/absolute/path/to/reviewrabbit` in the hook commands with that path. When you use a custom configuration file, pass the same `--config` option to the server and your hook commands.

## Codex

Merge these entries into `.codex/hooks.json` in a trusted checkout, or use `~/.codex/hooks.json` for a global install. Trust the updated hooks in Codex with `/hooks`. Use a Codex release with `onFailure` support.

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

Run `codex app-server daemon start` and use the same local daemon for Codex and ReviewRabbit to wake idle threads and relay native questions for saved threads. Set `agent.codex_socket` if the daemon uses a custom socket.

To show native questions and checklists, merge these settings into `~/.codex/config.toml` and open a new or unloaded thread.

```toml
[features]
default_mode_request_user_input = true

[tools.update_plan]
enabled = true
```

## Claude Code

Merge these entries into `.claude/settings.json` in a trusted checkout. Use Claude Code 2.1.295 or later for `onFailure`. The `asyncRewake` hooks allow later feedback to reach the original session.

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

The edit hook reviews `Edit`, `Write`, and `MultiEdit`. For notebooks, it asks the agent to use a complete `Write` because `NotebookEdit` cannot be previewed as exact bytes.

## Scope and permissions

The hooks above cover the named native tools. Use the harness permissions to restrict other writers such as shell commands or MCP tools whenever writes need review. Avoid having two hooks handle the same ReviewRabbit event or tools that rewrite native edit inputs after preview.

Set the exact worktrees in `trusted_projects`. If you install global Codex hooks, you can opt into all Git worktrees with `agent.review_git_worktrees: true`. Use `agent.trust_all_directories: true` to include edits outside Git as well.

[Read the full integration reference]({{ site.repository_url }}/blob/main/docs/agents.md)
