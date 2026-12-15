# Authorize local project review configuration

- **Status** Accepted
- **Date** 2026-12-15

## Context and problem statement

Operators need different review defaults and tools for different local projects. A project can contain files supplied by another contributor. Loading configuration from the workspace gives that file authority over review mode, ignored paths, and tool selection.

## Considered options

- Load project settings automatically for every reviewable directory. This minimizes setup and lets any reviewed checkout supply tool profiles and review policy.
- Keep all project overrides in the global file. This gives the operator direct control and makes it harder to keep settings near the project they describe.
- Let the operator authorize exact local roots to load project files. This keeps the settings in the project and gives the operator control over which projects can supply them.

## Decision outcome

Read `.reviewhatch.yaml` from the roots listed in global `trusted_project_configs` after checking their existing workspace authorization. Apply review mode, ignored paths, lint profiles, and language-server profiles over global defaults. Keep shared broker settings global. Import pull requests with operator settings.

## Consequences

- Explicit project settings can be maintained with the project. The operator must trust what an authorized root writes into its configuration.
- Omitted values inherit global defaults. Supplied lists replace inherited lists, including when empty.
- Changing a project configuration requires reloading the broker. Decisions on already submitted edits keep their original mode.
