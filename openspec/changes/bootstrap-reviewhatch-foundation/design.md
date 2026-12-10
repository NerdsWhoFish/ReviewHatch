# Design

## Context

The repository contains OpenSpec configuration and skills.
The first application build establishes the local runtime described in [the proposal](proposal.md) and [runtime spec](specs/local-app-runtime/spec.md).

## Goals / Non-Goals

- Give contributors one documented toolchain and task interface, with the same browser-to-API path in development and in the built application.
- Produce a standalone executable that can run locally without project files or external services.
- Keep review storage, agent integrations, remote access, and production deployment outside this foundation.

## Decisions

### Use one Go service and a static React frontend

Use Go's standard HTTP server and a React TypeScript frontend under `web/`, built by Vite.
The release build compiles the frontend first and embeds the generated assets in the Go executable.
Embed assets only in the packaged build path so backend development and tests can start from a checkout without generated frontend files.
A separate frontend service or server-side rendering would add another runtime without helping the local workflow.

In development, the loopback Vite server proxies `/api/` to the loopback Go server.
In the built application, Go serves both from one origin.
Keep API routing ahead of static asset handling so missing API paths return an API error.
Use the health request as the only initial UI interaction.

### Pin stable releases and put contributor tasks in mise

On December 10, 2026, the latest stable releases verified were Go `1.27.5` and React `19.3.1`.
Recheck the official sources when implementation starts and pin the then-current stable versions.
Keep `react` and `react-dom` aligned.
[Go releases](https://go.dev/dl/) · [React npm versions][react]

Use `mise.toml` to pin Go and a compatible Node.js LTS release.
Keep the Go module declaration consistent with the toolchain and use npm to lock frontend dependencies.
Expose setup, backend and frontend development, build, and test through `mise run`.
A Makefile alongside mise would duplicate the task interface, and floating version pins would make builds drift between contributors. [mise tasks](https://mise.jdx.dev/tasks/)

### Make diagnostics useful on a local machine

Use structured Go logs and OpenTelemetry around the HTTP boundary.
Propagate W3C TraceContext and Baggage without recording baggage contents.
Use route templates and stable attributes, and include trace and span IDs in request logs.
Configure OTLP HTTP/protobuf for traces, logs, and basic HTTP metrics through runtime settings.
A local instance without export configuration must remain usable and emit structured logs.
Tests can use an isolated collector endpoint.
Configure the approved self-hosted browser telemetry path when there is a production deployment to exercise it.
A collector address or credentials embedded in a release would make local operation depend on infrastructure and could expose secrets.

## Risks / Trade-offs

- Build the frontend before packaging Go to avoid stale assets, and exercise the resulting executable outside the checkout.
- Keep `/api/health` identical in development and in the packaged build, and test that unknown API paths return HTTP 404.
- Bound export and shutdown waits so a collector outage produces a sanitized diagnostic without interrupting local use.

## Migration Plan

This is the first application runtime, with no installed version or persisted data to migrate.

[react]: https://www.npmjs.com/package/react?activeTab=versions
