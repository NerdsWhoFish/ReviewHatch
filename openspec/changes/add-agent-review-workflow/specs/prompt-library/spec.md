# Spec Delta

## Purpose

Let operators edit the prompts ReviewHatch sends to agents and control how review context is included in those prompts.

## ADDED Requirements

### Requirement: File-backed outgoing prompts

Every ReviewHatch-authored prompt sent to an agent SHALL be rendered from a named Markdown file under `~/.config/reviewhatch/prompts/`.
ReviewHatch SHALL provide editable defaults and preserve operator edits during setup and updates.

#### Scenario: Customize review feedback

- **WHEN** an operator modifies the template for requesting changes
- **THEN** the next request-changes message uses that edited template
- **AND** it uses the same template source whether the message goes through a hook or a later session delivery

#### Scenario: Preserve an edited template

- **WHEN** setup or an upgrade runs after an operator has customized a prompt
- **THEN** the existing file remains intact

### Requirement: Documented template variables

ReviewHatch SHALL expose documented variables for each prompt event and validate that template variables match that event.
Lint prompts SHALL expose structured findings that templates can iterate over.

#### Scenario: Render linter findings

- **WHEN** linter findings cause a rejection
- **THEN** `linter-issue.md` receives the linter, file, line, column, rule, severity, and message when available for each finding
- **AND** that file determines the rendered prompt text

#### Scenario: A prompt cannot be rendered

- **WHEN** the required file is missing or the template is invalid
- **THEN** ReviewHatch shows the affected event and template and keeps any feedback pending
- **AND** it never substitutes a hardcoded prompt or releases an edit denied by lint or review
