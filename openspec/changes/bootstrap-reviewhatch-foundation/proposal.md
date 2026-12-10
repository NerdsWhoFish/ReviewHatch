# Proposal

## Why

ReviewHatch has an OpenSpec workspace but no application runtime.
Establish a Go backend and React frontend that contributors can run and verify locally before adding review workflows.

## What Changes

- Establish a single repository for the Go server and React frontend, using the latest stable versions of both when implementation starts.
- Provide a local application page and health endpoint to verify that the browser and server work together.
- Use mise to pin the development tools and expose the development, build, and test tasks.
- Build a standalone executable that serves the compiled frontend.
- Establish structured logging, trace propagation, and configurable telemetry export for the application runtime.

## Capabilities

### New Capabilities

- `local-app-runtime` provides the local server and browser entry point, a reproducible build, and basic runtime diagnostics.

### Modified Capabilities

## Impact

This introduces the application entry point, frontend workspace, build and test tooling, and contributor documentation.
Agent hooks, patch approval, inline comments, the review inbox, and deployment are outside this change.
