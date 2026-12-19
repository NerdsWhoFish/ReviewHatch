---
title: Lint and language-server checks
description: Return diagnostics before the proposed edit reaches disk.
intro: ReviewRabbit runs configured tools against the proposed files. A blocking lint finding or an error diagnostic on an edited file stops the write before agent review.
caption: gopls flags an invalid return on the proposed line and the edit is rejected.
secondary_capture: { slug: check-stages, caption: "The Inbox displays queued edits and the active lint and language-server stages." }
featured: true
---

## Follow each stage

The Inbox shows **Queued**, **Linting**, **Checking language servers**, and **AI review** as applicable. Codex can collect compatible native edits in a short window. Claude Code normally checks each held edit call. The pipeline runs when the edits are ready, even while the originating agent keeps working.

## Configure the tools you already use

Choose file or project lint profiles and language servers for specific extensions. Tools run with restricted filesystem and network access against captured source. The coding agent gets required check failures directly, with findings on the proposed lines when available.

[See Ruff and gopls configuration](/docs/configuration/#linters-and-language-servers)
