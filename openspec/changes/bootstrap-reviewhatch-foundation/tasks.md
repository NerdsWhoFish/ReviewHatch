# Tasks

## 1. Toolchain and repository layout

- [x] 1.1 Recheck the latest stable Go and React releases at implementation time. Pin Go and a supported Node.js LTS in `mise.toml`, align `go.mod` with the Go pin, and pin matching `react` and `react-dom` versions in the frontend manifest and npm lockfile. Verify the active tool and resolved dependency versions against those pins.
- [x] 1.2 Add the Go module and Vite React TypeScript workspace. Add a mise setup task that uses the lockfile, document the prerequisites and setup in the README, and verify that a fresh checkout can install exactly those dependencies.

## 2. Local server and browser

- [x] 2.1 Implement the loopback Go server with `GET /api/health` and clear startup errors. Verify the JSON response, unknown API route behavior, and port conflict handling with focused tests.
- [x] 2.2 Render the ReviewHatch page with pending, reachable, and unreachable states. Configure the Vite `/api/` proxy, document the mise development tasks, and verify that the browser displays both outcomes against the Go server.
- [x] 2.3 Add mise build and test tasks and document their output and usage. Verify the test task from a checkout without generated assets and start the built executable outside the checkout to verify that it serves its bundled assets.

## 3. Runtime diagnostics

- [x] 3.1 Add structured request logs, HTTP spans, and W3C TraceContext and Baggage propagation. Verify route-template attributes and matching trace and span IDs with captured telemetry, and confirm that query strings, bodies, baggage contents, and sensitive headers are absent.
- [x] 3.2 Configure optional OTLP HTTP/protobuf export for logs, traces, and basic HTTP metrics with bounded shutdown. Document runtime settings and verify the signals in an isolated test collector, local operation with export disabled, and a sanitized diagnostic when export fails.

## 4. Integration verification

- [x] 4.1 Run the documented mise setup, build, and test tasks from a fresh checkout. Verify the same health contract in development and from the standalone executable, and confirm the standalone listener is loopback-only.
