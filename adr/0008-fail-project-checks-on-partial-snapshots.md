# Fail project checks on partial snapshots

- **Status** Proposed
- **Date** 2026-12-17

## Context and problem statement

Project-scoped lint copies the matched project into a frozen snapshot. Files that are symbolic links, hard links, unreadable, or over the snapshot limits are left out unless the profile declares them. A linter that cannot see its configuration or a module can fall back to defaults or skip code and report fewer findings. The edit then passes a required check that did not run on the project.

## Considered options

- Keep leaving optional files out silently. Checks keep running on projects with links or large files, and a missing configuration can weaken a required check without any signal.
- Fail only when a left-out file looks like configuration. This keeps noise low, but names and formats vary by tool, so the check stays open for configurations the list does not know.
- Copy in-root symbolic links as the files they point to. This keeps more projects complete, but it needs a bounded, symlink-safe resolver and still leaves hard links and oversized files out.
- Record why files were left out on the snapshot and fail project-scoped checks when any were. A partial project blocks the edit with a reason the operator can fix.

## Decision outcome

Record the distinct reasons (`linked`, `oversized`, `unreadable`) on the snapshot. Project-scoped required checks fail with kind `incomplete_snapshot` when links or unreadable files are omitted. An oversized optional file also causes a failure unless the profile declares its required configuration and ancillary inputs in `contextFiles`. Capture enforces the size and file-count limits on declared inputs and matched source files independently of this policy. Files Git ignores are omitted from discovery. A tracked file deleted in the worktree counts as absent. File-scoped checks discover no optional inputs. Navigation keeps its context-limit message.

### Consequences

- Project checks surface unexpected omissions that could alter tool behavior.
- Projects that keep tracked symbolic links or hard links within a check's root fail until the files are ignored, replaced, or the root markers are narrowed.
- For projects with oversized assets, operators must declare required inputs or arrange for the unrelated files to fall outside snapshot discovery.
- The message names the reasons without paths, so the operator may need to inspect the project to find the files.
- Copying in-root links as files remains an option that would reduce these failures.
