# Tasks

## 1. Store and update session names

- [ ] 1.1 Add optional native-title and explicit-name metadata and resolve the public label. Verify legacy store records, repeated registration, unavailable metadata, explicit clears, and precedence across restart.
- [ ] 1.2 Add the authenticated self-rename operation and CLI command. Verify a valid set or clear persists, invalid and unauthorized updates leave the session intact, and only an effective update emits an Inbox change event. Document both commands and the naming order.

## 2. Discover native titles

- [ ] 2.1 Read Codex thread names over the configured app-server socket and reuse the thread and workspace validation. Verify named and unnamed responses, mismatched identity, timeouts, and later title changes.
- [ ] 2.2 Accept Claude Code's `session_title` and let other adapters report optional native-title metadata. Verify title-bearing and legacy hook fixtures and document when each host refreshes.
- [ ] 2.3 Instrument native lookups and updates with bounded outcomes. Verify captured telemetry excludes display names, session identifiers, and project paths, and a discovery failure leaves review decisions and delivery available.

## 3. Present session identity in the Inbox

- [ ] 3.1 Verify provenance for Codex and Claude Code marks before bundling approved assets. Exercise known and unknown providers, local-only requests, readable dark-mode marks, and accessible provider labels.
- [ ] 3.2 Render the same resolved names across the sidebar, mobile picker, queue, and review metadata. Verify long labels, duplicate names, independent sidebar scrolling, keyboard selection, and the mobile picker.

## 4. Verify the live workflow

- [ ] 4.1 Exercise two Codex sessions in one Inbox. In one session pick up a configured host title, set a ReviewHatch name, change the host title, and clear the override. In the other session use the same display name. Verify the visible updates, open draft retention, and feedback delivery to the original session.
