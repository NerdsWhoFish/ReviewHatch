# Spec Delta

## Purpose

Provide a local application runtime that serves the ReviewHatch browser interface and exposes diagnostics for contributors and operators.

## ADDED Requirements

### Requirement: Local application startup

ReviewHatch SHALL serve the browser interface and API from one loopback origin by default when started from its built executable.
Running the executable SHALL require neither a source checkout nor a frontend toolchain.

#### Scenario: Start a built executable

- **WHEN** a user starts the built executable from an unrelated working directory
- **THEN** it reports the local URL and serves the ReviewHatch page and its frontend assets at that origin

#### Scenario: Listener cannot start

- **WHEN** the configured local port is already in use
- **THEN** startup exits with a nonzero status and explains the listen failure

### Requirement: Browser-to-server health check

The local API SHALL expose `GET /api/health` with a successful JSON response when the server is running.
The browser page SHALL distinguish a healthy response from a failed request.

#### Scenario: Health check succeeds

- **WHEN** the browser page receives a successful health response
- **THEN** it displays that the server is reachable

#### Scenario: Health check fails

- **WHEN** the health request fails or returns an invalid response
- **THEN** the browser page displays that it could not reach a healthy server

#### Scenario: Unknown API route

- **WHEN** a client requests an unknown path under `/api/`
- **THEN** the server returns HTTP 404 without serving the application page

### Requirement: Repeatable contributor setup

A fresh checkout SHALL declare exact development tool and dependency versions and provide documented tasks for development, building, and testing.

#### Scenario: Start from a fresh checkout

- **WHEN** a contributor installs the declared toolchain and runs the documented build and test tasks
- **THEN** both tasks use the declared tools and dependencies and the build produces the standalone executable

### Requirement: Runtime diagnostics

The server SHALL write structured logs and correlate request logs with traces.
It SHALL support OTLP HTTP/protobuf export through a configured collector and operate locally without a collector.
Telemetry SHALL exclude request bodies, raw URLs, query strings, sensitive headers, and credentials.

#### Scenario: Run without telemetry configuration

- **WHEN** a contributor starts the application without a collector configured
- **THEN** it serves the UI and API and writes structured logs locally without making telemetry export requests

#### Scenario: Exercise an instrumented route

- **WHEN** a configured instance handles a health request with valid W3C trace context
- **THEN** its request span continues that trace and its structured request log carries the corresponding trace and span IDs
- **AND** the route attribute is a route template and the diagnostics omit the request query string and body
