# Restrict agent reviewer authority and reuse sessions per chat

- **Status** Proposed

## Context and problem statement

Operators want configurable Codex and Claude reviewers to give independent opinions on the same change. A reviewer's prompt and the files it reads may both contain instructions. If the reviewer can invoke a write tool, that content can induce it to modify the project or perform an external action outside the originating chat's review. A verdict must refer to the frozen revision it was asked to inspect.

Blocking edits need reviewer results before the human decides, within a bounded wait. Non-blocking edits need to preserve their normal application and lint flow. A reviewer that sees several successive batches can use that context without repeatedly reintroducing the project.

## Considered options

- Copy the originating harness permissions and ask the reviewer to avoid writes in its prompt. That preserves shell and MCP access, while relying on the model to enforce the write boundary.
- Provide a shell with operating-system restrictions. That can protect local paths, while external changes through networked or MCP tools require their own enforcement. It also makes the usual shell workflow depend on host-specific sandbox behavior.
- Run each reviewer with a defined read-only tool surface and an assignment-scoped verdict tool. Keep independent native conversation state for each chat and profile.

## Decision outcome

Use native harness authentication with a reviewer-specific tool surface. Remove general shell execution, editing tools, inherited custom MCP tools, and bypass permissions. Accept a verdict only for its current assignment and revision. A reviewer may approve with an optional reason or request changes with a required reason. Enable a project to supply reviewer prompts only when its exact root has explicit reviewer-config authorization in addition to existing project-config trust. [ADR 0004](0004-authorize-local-project-review-configuration.md)

Run one conversation per originating chat and enabled profile. Start it when the first assignment runs, reuse it for later batches, and serialize turns within it. Dispatch different profiles independently. Retry a turn that ends without a verdict within the profile's turn and time bounds. A deadline, exhausted turn limit, harness failure, or operator skip settles the assignment as skipped.

For a blocking edit, dispatch to the reviewers after required lint. The human decision becomes available after all assignments settle. For a non-blocking edit, dispatch after ordinary application and required lint. Send reviewer denials back as asynchronous feedback. A reviewer verdict never authorizes a write. Keep each assignment attached to its immutable reviewed revision. [ADR 0010](0010-lint-non-blocking-edits-at-turn-boundaries.md)

## Consequences

- Reviewers can inspect proposed content and record decisions without gaining editing authority.
- Reviewers have less project and service access than the originating agent. Any future custom tool integration needs an enforceable read-only grant.
- Reusing a conversation preserves useful context and costs more native session state as operators enable additional profiles. Each reviewer still needs the current frozen revision for every verdict.
- A blocking review can take longer before it is ready for a human decision. The Inbox shows the individual progress and allows the operator to skip a slow or redundant assignment.
- A non-blocking denial can arrive after other edits have landed. Its verdict remains attached to the batch it evaluated.
