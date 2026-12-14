# Allow opt-in browser access over trusted LAN HTTP

- **Status** Accepted
- **Date** 2026-12-14

## Context and problem statement

ReviewHatch serves the browser locally and offers authenticated HTTPS through a proxy. Operators want to open the same Inbox from a phone on a trusted LAN using one setting and the existing ReviewHatch process. Review contents and decisions require an explicit choice about who can reach the listener.

## Considered options

- Keep remote access behind the authenticated HTTPS proxy. This provides authentication and encryption and needs a separate process and proxy configuration.
- Accept an explicit bind to one private address. This lets the operator use the Inbox directly over HTTP and makes network reachability the access boundary.
- Accept a wildcard bind. This is easy to configure and exposes the Inbox on every interface, including interfaces outside the intended LAN.

## Decision outcome

~~Allow `listen.address` to bind one loopback or private IP.~~ [IPv4 wildcard decision](0002-allow-ipv4-wildcard-listener.md#decision-outcome) Default to IPv4 loopback. For direct HTTP, ~~accept browser requests for the configured host and~~ [IPv4 wildcard decision](0002-allow-ipv4-wildcard-listener.md#decision-outcome) require the exact browser origin for writes. Continue supporting authenticated HTTPS over the private browser socket and keep the agent API on its own Unix socket.

### Consequences

- An operator can open the Inbox from another device by setting the host's private IP address and restarting ReviewHatch.
- Anyone who can reach the direct listener can read review contents and make decisions. Operators choosing it need a trusted network and may need to update the setting when the host address changes.
- Hosts that need authentication or encryption can keep the direct listener on loopback and use the existing proxy.
