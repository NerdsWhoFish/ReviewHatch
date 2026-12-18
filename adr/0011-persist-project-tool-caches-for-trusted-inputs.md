# Persist project tool caches for trusted inputs

- **Status** Accepted
- **Date** 2026-12-18

## Context and problem statement

Every required check ran with a fresh `HOME`, so golangci-lint started with an empty analysis cache and Go started with an empty build cache. The read-only seed from [ADR 0006](0006-read-trusted-go-build-cache-for-lint.md) only helped with dependencies. Go action IDs include the package directory, and each review snapshot has a new directory, so packages from the project itself never hit the seed. On a large Go service, one edit to `server/resolvers/stack` took about 4.9 seconds to snapshot and 26.5 seconds to lint, and a second edit took just as long. Run directly with warm caches, the same check took about 2 seconds. Language servers had the same problem. Each review revision started gopls with an empty build cache and an empty gopls file cache, so the first hover on every revision took 12 to 13 seconds.

A cache that persists between runs must not let one run change what a later run reports. A sandboxed tool can write anything to a writable cache. Source files alone cannot make golangci-lint run code. Configuration can: `.golangci.yml` can load a Go plugin, and that plugin then runs inside the sandbox. Without the change below, a proposal the reviewer later rejects could leave cache entries behind that hide findings in later runs.

## Considered options

- Keep every cache private. This is safe and keeps cold runs on every edit.
- Share one writable cache for all projects. This gives the best reuse, and any run that executes untrusted code can affect every project.
- Copy a trusted cache into each sandbox. Copying 565 MB took 27 seconds, longer than the check it would speed up.
- Persist a writable cache for each project and profile. Grant it only to runs whose inputs that can direct execution are already live. Build with `-trimpath` so entries do not depend on the snapshot directory.

## Decision outcome

Native edit and turn checks receive a persistent cache directory under the broker data directory. The directory is keyed by the resolved project root, the profile name, its command, and its runtime paths. A run gets the directory when it lints live workspace content, or when every pending change matches the profile's `files` and none matches its `configFiles`. Other runs, including pull request reviews, keep private caches.

The directory holds `GOLANGCI_LINT_CACHE` and a Go build cache with `GOFLAGS=-trimpath`. A run that uses it skips the operator build-cache seed, because entries in that seed are keyed without `-trimpath` and would never match. golangci-lint trims its own entries after five days without use. `go list` skips the Go build cache trim, so ReviewHatch applies the same five-day rule once a day. A project directory unused for 14 days is removed.

This replaces the seed for runs that receive a project cache. [ADR 0006](0006-read-trusted-go-build-cache-for-lint.md) still applies to runs that keep a private cache.

Language servers for edit and local-change reviews get a separate project cache, keyed in the same way, holding `GOPLSCACHE` and a Go build cache. The before side always qualifies, because it was live when it was captured. The after side qualifies when every changed path matches the profile's `files`. Pull request reviews keep private caches. gopls lists packages without compiling project code, so its build cache works without `-trimpath`. With `-trimpath`, its first load took twice as long. A configured `goBuildCache` seed still serves reads in front of the project cache. gopls first collects garbage five minutes after it starts, and most review sessions end before then. So ReviewHatch applies gopls's own rule once a day: files unused for five days are removed.

Lint snapshots also skip the unused before tree and remove their files in the background.

### Consequences

- On the measured service, a warm edit check takes about 8 seconds instead of 27. Most of the remaining time is golangci-lint analyzing the changed package.
- The first hover on a new revision takes 6 to 8 seconds instead of 12 to 13.
- The first run for a project builds the cache from nothing and can take longer than a seeded run did.
- A Go build cache for a large project can take several gigabytes of disk.
- A pending change limited to source files can still write entries for that project and profile. For golangci-lint, source files cannot load plugins. A profile whose `files` globs include files its tool executes, such as `eslint.config.js`, must list those files in `configFiles`.
- An agent shell that can write to the broker data directory can still change these caches. Host sandboxing remains responsible for that path.
- Tool output positions in dependencies use trimmed paths. Findings in the reviewed files keep their usual paths.
