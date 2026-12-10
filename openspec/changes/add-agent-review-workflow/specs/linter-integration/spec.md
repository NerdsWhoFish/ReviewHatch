# Spec Delta

## Purpose

Validate proposed edits with the linters a project actually uses and give the originating agent actionable findings before a rejected edit is written.

## ADDED Requirements

### Requirement: Configurable linter support

ReviewHatch SHALL accept linter profiles in `~/.config/reviewhatch/reviewhatch.yaml` for tools and languages beyond its bundled profiles.
A profile SHALL define matching files or project scope, invocation, how findings are read, and which findings reject a change.

#### Scenario: Enable a custom linter

- **WHEN** an operator configures a compatible linter with a supported output mapping
- **THEN** it runs for applicable proposals without a ReviewHatch code change
- **AND** the Inbox identifies the linter and the results

### Requirement: Discover project lint configuration

Enabled profiles SHALL be able to find and use their native configuration from a trusted project root.
Operator settings SHALL control which discovered profiles can run, and project content SHALL not be able to register executable commands on its own.

#### Scenario: Project already configures an enabled linter

- **WHEN** an eligible edit belongs to a project with a recognized configuration file
- **THEN** the enabled linter uses the project's native rules when checking the proposed revision

### Requirement: Lint the proposed revision before writing

ReviewHatch SHALL run applicable required lint checks against the proposed revision without writing to the live checkout.
A finding that matches a blocking rule SHALL deny the edit in either mode and send feedback rendered from `linter-issue.md`.

#### Scenario: Linter detects a rule violation

- **WHEN** the proposed revision violates a configured blocking rule
- **THEN** the live checkout stays unchanged and structured findings appear on the review item
- **AND** the originating agent receives the configured lint prompt automatically

#### Scenario: A required check cannot finish

- **WHEN** a required linter cannot start, exceeds its time limit, or returns unreadable output
- **THEN** ReviewHatch reports the check failure separately from rule findings
- **AND** it does not release the edit as a lint pass

#### Scenario: All required checks pass

- **WHEN** the applicable linters complete without blocking findings
- **THEN** blocking items advance to human review and non-blocking items can be released
