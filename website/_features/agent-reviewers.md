---
title: Agent reviewers
description: Give a focused Codex or Claude reviewer a seat on a chat.
intro: Enable a regression reviewer for a refactor, an ADR reviewer for a design change, or several profiles for one chat.
caption: A regression reviewer has approved the change while the ADR reviewer is still working.
secondary_capture: { slug: agent-reviewer-settings, caption: "Per-session reviewer settings show each profile's purpose, model, and effort." }
featured: true
---

## Choose who reviews the next batch

Expand **Agent reviewers** in a session and select the profiles you want. Set `enabled: true` on a profile to turn it on for newly registered chats. Existing chats keep their selections.

## See verdicts alongside the diff

Reviewers get the frozen unified diff and check findings once required checks pass. Profiles run in parallel with one conversation per chat and profile. A working directory change starts a fresh conversation in the new scope. Each reviewer can read and return a verdict. Their tool access excludes general shell, editing, inherited custom MCP, and bypass permissions.

ReviewRabbit asks again if a reviewer ends its turn without deciding. An assignment that runs out of time or turns is marked **Skipped**. You can also skip an assignment from the Inbox.

[Configure reviewer profiles](/docs/configuration/#agent-reviewers)
