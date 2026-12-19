---
title: Blocking and non-blocking modes
description: Choose the sessions that need your approval before every write.
intro: Both modes run required checks and enabled agent reviewers before a native edit can land. Choose which sessions also wait for your approval.
caption: The Inbox session menu offers blocking and non-blocking review.
---

## Blocking

Review the proposed diff and leave notes while agent reviewers work. After they finish, approve the write or request changes. Their verdicts inform your decision, and you can approve after an agent reviewer requests changes.

## Non-blocking

The edit can land when required checks pass and enabled reviewers settle without a denial. If an agent reviewer denies the edit, the coding session receives its reason and any saved human notes immediately. You can revisit an applied edit and send feedback on its exact revision.

## Change the mode for a session

Use the session actions menu, or run `reviewrabbit agent mode blocking` or `reviewrabbit agent mode non-blocking` from the coding session. Existing proposals keep the mode they were submitted with.
