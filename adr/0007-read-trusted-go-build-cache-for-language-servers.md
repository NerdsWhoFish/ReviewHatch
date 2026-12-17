# Read a trusted Go build cache in language servers

- **Status** Proposed
- **Date** 2026-12-17

## Context and problem statement

[ADR 0006](0006-read-trusted-go-build-cache-for-lint.md) gave lint profiles read access to a trusted Go build cache and kept language servers on private caches. gopls loads a workspace with `go list`, which uses the build cache for cgo and compiled file results. Each language-server session starts with an empty cache, and each new review revision starts a new session.

On the ReviewHatch Go fixture, four cold gopls hover requests across fresh snapshots averaged 1.22 seconds with an empty build cache and 0.90 seconds with the trusted seed. Warm requests in the same session took 1 millisecond in both configurations.

## Considered options

- Keep language-server caches private and cold. This keeps the current behavior and repeats the cache work for every revision.
- Make the operator build cache writable for language servers. ADR 0006 rejected this for lint because a proposed change could alter entries used by later builds. The same risk applies here.
- Serve trusted hits read-only through the ADR 0006 cache protocol, with new artifacts in the session's scratch directory.

## Decision outcome

Allow `goBuildCache` on a language-server profile in the operator configuration. The session reads hits from the trusted seed through `GOCACHEPROG` and stores new artifacts in its private scratch directory, as ADR 0006 does for lint.

### Consequences

- Cold gopls sessions can reuse compiled results from the operator's build cache.
- The sandbox has read-only access to the seed.
- The ReviewHatch cache helper adds a process and depends on Go's cache disk format.
- A missing or empty seed falls back to the private cache.
