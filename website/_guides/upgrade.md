---
title: Upgrade
description: Update ReviewRabbit or move an existing ReviewHatch installation to the new name.
order: 4
---

## Upgrade ReviewRabbit

On a Homebrew installation, run `brew upgrade --cask reviewrabbit`. If you installed an archive, verify the checksum and replace the binary with the matching platform build from [GitHub releases]({{ site.repository_url }}/releases). Restart the broker and check `reviewrabbit --version`.

## Move from ReviewHatch

For an existing Homebrew cask, update the tap and migrate the installed cask before upgrading.

```sh
brew update
brew migrate --cask nerdswhofish/tap/reviewhatch
brew upgrade --cask nerdswhofish/tap/reviewrabbit
```

The migrated cask installs both command names, so existing hooks can keep using the old Homebrew executable path until you update them.
For an archive installation, download the new archive and update the absolute executable path in [your native hooks](/docs/agents/).

Stop the old broker and start `reviewrabbit`.
If your existing installation uses a custom configuration path, keep supplying the same `--config` to the server and hooks.

ReviewRabbit can continue using the existing `~/.config/reviewhatch/reviewhatch.yaml` and its data when a new default config is absent. Check the loaded settings with `reviewrabbit config check`. Existing `.reviewhatch.yaml` project files remain supported. New project files use `.reviewrabbit.yaml`.

After changing a hook path, reload the hook settings.
Install the `reviewrabbit` agent skill if you use it in your harness.
Start a new agent session and verify a test edit in its Inbox.
