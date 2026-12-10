# Spec Delta

## Purpose

Give operators a consistent command-line interface for starting ReviewHatch, configuring review tools, and connecting agent sessions.

## ADDED Requirements

### Requirement: Preserve the standalone launch workflow

Running the executable without arguments SHALL start the local ReviewHatch server as before.
The CLI SHALL expose help and documented commands for setup, configuration validation, and agent integration.

#### Scenario: Start without arguments

- **WHEN** an operator starts the standalone executable using an existing port or telemetry environment override
- **THEN** ReviewHatch honors the override and starts the loopback server with the existing health endpoint

#### Scenario: Discover integration commands

- **WHEN** an operator requests CLI help
- **THEN** the output identifies the supported commands and how to get configuration and hook guidance

### Requirement: Operator-owned configuration

The CLI SHALL load `~/.config/reviewhatch/reviewhatch.yaml` for ReviewHatch settings, including enabled linters and language-server profiles.
It SHALL validate configuration before use and report the location of invalid entries without echoing secrets.

#### Scenario: Set up a new operator profile

- **WHEN** an operator initializes ReviewHatch for the first time
- **THEN** the CLI prepares an editable configuration and prompt directory
- **AND** repeating setup preserves existing files

#### Scenario: Detect invalid configuration

- **WHEN** a configuration file contains an invalid or ambiguous tool profile
- **THEN** validation identifies the offending entry and no process is started from that profile
