# Spec Delta

## Purpose

Allow an operator to use a remote agent host's Inbox from an ordinary phone or desktop browser without exposing agent control to unauthenticated visitors.

## ADDED Requirements

### Requirement: Opt-in authenticated remote access

ReviewHatch SHALL retain loopback local startup and support an explicitly configured authenticated HTTPS browser URL for each agent host.
Remote requests SHALL be authorized before they can access review data, events, or decisions.

#### Scenario: Review work on a remote agent host

- **WHEN** an authorized reviewer opens a configured host URL from another device
- **THEN** the reviewer sees that host's Inbox with its agent spaces and pending items
- **AND** the reviewer can use the same diff, annotation, navigation, and decision features as a local reviewer

#### Scenario: Unauthenticated remote request

- **WHEN** a request reaches the remote Inbox without valid authentication
- **THEN** it cannot read review contents or event streams, submit decisions, or impersonate an agent

### Requirement: Host and role isolation

Each remote Inbox SHALL act on the workspace and sessions of its own agent host.
Browser access SHALL be separate from agent integration credentials, and remote review actions SHALL use the same live request and revision checks as local actions.

#### Scenario: An old remote tab submits a decision

- **WHEN** a remote reviewer acts on an item already resolved or replaced on the host
- **THEN** the Inbox shows its current state without applying a second decision

#### Scenario: Browser attempts an agent operation

- **WHEN** an authenticated browser requests the agent hook or delivery interface
- **THEN** the browser session does not grant permission to register or act as an agent
