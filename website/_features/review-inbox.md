---
title: Review Inbox
description: Find the exact change and the agent that proposed it.
intro: One Inbox shows the sessions on the host, what each agent is working on, and which changes need your attention.
caption: The Inbox groups changes that need review, automated review work, and recent activity.
featured: true
---

## Open a session and follow its work

Select a session in the sidebar. Its pending reviews and recent activity follow the native thread across trusted worktrees. A session can share its name and current focus with `reviewrabbit agent name` and `reviewrabbit agent describe`.

## Follow an edit from proposal to disk

Open a queued edit to see its diff and the current check. **Needs review** means the write is waiting for your decision. **Released** means the native tool may write. **Applied** means the host confirmed that the change reached disk.

Use the session menu to change its review mode or close it. A closed session stays visible while it has pending reviews. The next submission brings the session back.
