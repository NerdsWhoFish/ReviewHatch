# Spec Delta

## Purpose

Allow an operator to use a remote agent host's Inbox from an ordinary phone or desktop browser without exposing agent control to unauthenticated visitors.

## ADDED Requirements

### Requirement: Opt-in authenticated remote access

ReviewHatch SHALL retain loopback local startup and support an explicitly configured authenticated HTTPS browser URL for each agent host.
The authenticated HTTPS entry point SHALL authorize requests before they can access review data, events, or decisions.

#### Scenario: Review work on a remote agent host

- **WHEN** an authorized reviewer opens a configured host URL from another device
- **THEN** the reviewer sees that host's Inbox with its agent spaces and pending items
- **AND** the reviewer can use the same diff, annotation, navigation, and decision features as a local reviewer

#### Scenario: Unauthenticated remote request

- **WHEN** a request reaches the authenticated HTTPS entry point without valid authentication
- **THEN** it cannot read review contents or event streams, submit decisions, or impersonate an agent

### Requirement: Opt-in direct access on a trusted LAN

ReviewHatch SHALL allow an operator to bind the browser listener to a specified private IP for direct HTTP on a trusted LAN. Direct browser requests SHALL use the configured host, and browser writes SHALL use the same origin.
When configured with `0.0.0.0`, the browser listener SHALL bind all IPv4 interfaces and accept requests whose host matches the connection's private or loopback IPv4 destination. It MAY accept `localhost` for a loopback destination.

#### Scenario: Enable direct LAN access

- **WHEN** the operator configures a private IP address and restarts ReviewHatch
- **THEN** the Inbox is reachable over HTTP on that IP
- **AND** the agent API remains on its private socket

#### Scenario: Use the same configuration after a LAN address change

- **WHEN** the configured listener is `0.0.0.0` and the host acquires a new private IPv4 address
- **THEN** the Inbox accepts requests at the new address without a configuration change
- **AND** browser writes still require the same origin

### Requirement: Host and role isolation

Each remote Inbox SHALL act on the workspace and sessions of its own agent host.
Browser access SHALL be separate from agent integration credentials, and remote review actions SHALL use the same live request and revision checks as local actions.

#### Scenario: An old remote tab submits a decision

- **WHEN** a remote reviewer acts on an item already resolved or replaced on the host
- **THEN** the Inbox shows its current state without applying a second decision

#### Scenario: Browser attempts an agent operation

- **WHEN** an authenticated browser requests the agent hook or delivery interface
- **THEN** the browser session does not grant permission to register or act as an agent
