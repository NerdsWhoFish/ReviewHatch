# ReviewHatch

ReviewHatch is a local app for reviewing coding-agent changes.
The foundation provides a Go server, a React page, and a health check.

## Setup

Install [mise](https://mise.jdx.dev/getting-started.html), then run these commands from the repository root.

```sh
mise install
mise run setup
```

The repository pins Go and Node.js in `mise.toml`.
The setup task installs the dependencies declared by the Go module and the frontend lockfile.

## Development

Run `mise run dev-server` and `mise run dev-web` in separate terminals.
Open <http://127.0.0.1:5173> to check whether the Go API is reachable.
Vite forwards `/api/` to the Go server on port 41871.
If that port is occupied, set the same `REVIEWHATCH_PORT` in both terminals.

## Build and test

```sh
mise run test
mise run build
./bin/reviewhatch
```

The test task runs without a generated frontend bundle.
The build embeds the compiled UI in `bin/reviewhatch`, which serves the browser and API on <http://127.0.0.1:41871>.
The executable runs from any directory without a frontend toolchain.
`REVIEWHATCH_PORT` changes the port, and `0` lets the OS choose an available one.
The startup log reports the actual URL.

## Diagnostics

Structured logs go to stderr, with trace and span IDs on request records.
Set `REVIEWHATCH_OTLP_ENDPOINT` to the base URL of your OTLP/HTTP collector to export traces, logs, and HTTP request duration metrics.
For example, a local collector can listen at `http://127.0.0.1:4318`.
Leave it unset to run without exporting telemetry.
Request attributes use route templates and omit bodies, query strings, headers, and baggage values.
