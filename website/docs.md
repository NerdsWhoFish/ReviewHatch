---
layout: guide
title: Get started
description: Install ReviewRabbit on your agent host and review your first edit.
permalink: /docs/
---

## Install ReviewRabbit

On macOS, install the cask with Homebrew.

```sh
brew install --cask nerdswhofish/tap/reviewrabbit
```

If Homebrew asks you to trust the package, review the [cask definition](https://github.com/NerdsWhoFish/homebrew-tap/blob/main/Casks/reviewrabbit.rb), run `brew trust --cask nerdswhofish/tap/reviewrabbit`, and retry the install.

On Linux, choose the archive for your architecture from the [GitHub releases]({{ site.repository_url }}/releases). Verify it against the release checksums and put `reviewrabbit` on your `PATH`. Install Bubblewrap on Linux to run configured linters and language servers.

## Trust a checkout and start the Inbox

Run `reviewrabbit setup` to create `~/.config/reviewrabbit/reviewrabbit.yaml` and its feedback templates. Add the absolute path of a local checkout or worktree to the YAML.

```yaml
trusted_projects:
  - /absolute/path/to/my-worktree
```

Then check the settings and start the server.

```sh
reviewrabbit config check
reviewrabbit
```

Open <http://127.0.0.1:41871> on the host. For a browser elsewhere on your network, follow the [remote Inbox guide](/docs/remote/).

## Connect your coding agent

Install the [Codex or Claude Code hooks](/docs/agents/) in your checkout and start a new agent session there. Ask it to make a small edit with its native file tool. Open the change in the Inbox, inspect the diff, and approve it. **Applied** confirms the host reported the reviewed write.

Next, add [lint and language-server profiles](/docs/configuration/#linters-and-language-servers) or [agent reviewers](/docs/configuration/#agent-reviewers) for this project.

## Turn on Inbox notifications

Choose **Notifications** in the Inbox header and grant permission in your browser. Leave the Inbox open. A supported browser can alert you to new reviews or questions while the page is out of focus. Browser notifications require a secure context such as loopback HTTP or HTTPS. The review chime can be controlled separately in [Inbox settings](/docs/configuration/#inbox-preferences).
