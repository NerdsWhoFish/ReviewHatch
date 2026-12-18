# Read a trusted Go build cache during lint

- **Status** Accepted
- **Date** 2026-12-15

## Context and problem statement

Required Go checks use frozen source and a fresh writable sandbox. A read-only module cache provides downloaded sources. Recompiling those dependencies for each edit still delays the check.

## Considered options

- Keep every cache private and cold. This retains the simplest sandbox and repeats dependency compilation.
- Make the operator build cache writable inside the sandbox. This permits efficient reuse and gives a proposed change a way to alter cache entries used by future builds.
- Copy the trusted cache into each sandbox. This preserves isolation while introducing work proportional to the full cache size.
- Serve trusted hits directly with Go's cache protocol and keep new artifacts in the private sandbox. This keeps reuse proportional to what Go requests and requires a reader for Go's disk cache records.

## Decision outcome

Allow the operator to configure a trusted Go build cache on a lint profile. ~~Go reads hits from the read-only seed and stores new artifacts in scratch.~~ ([superseded for runs with a project cache](0011-persist-project-tool-caches-for-trusted-inputs.md#decision-outcome)) Cache misses use the normal build path against the frozen source. Project profiles inherit the operator's configured profile when they omit their lint list.

## Consequences

- Lint keeps its existing scope, required checks, and filesystem permissions.
- Cache compatibility depends on Go's action keys and the seed's disk format. A missing entry uses the usual build path.
- The optimization is available to lint profiles. Language servers continue to use the caches in their own sessions.
