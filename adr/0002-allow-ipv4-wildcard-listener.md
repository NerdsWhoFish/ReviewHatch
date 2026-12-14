# Allow an explicit IPv4 wildcard browser listener

- **Status** Accepted
- **Date** 2026-12-14

## Context and problem statement

[ADR 0001](0001-opt-in-trusted-lan-http.md) allows direct HTTP on a trusted LAN by binding one private IP. A host that receives its address through DHCP can lose browser access when that address changes. The operator wants a configuration that follows the host's IPv4 addresses.

## Considered options

- Keep the explicit private bind. It serves a single interface and requires a configuration update when its address changes.
- Accept wildcard binds and any browser host. This avoids configuration changes and permits a DNS name controlled by another party to reach the Inbox after rebinding.
- Accept the IPv4 wildcard and check the destination of each connection. This follows address changes while limiting browser access to the intended local address.

## Decision outcome

Accept `0.0.0.0` for `listen.address` and bind an IPv4-only socket. In wildcard mode, serve the Inbox when the connection arrives on a private or loopback IPv4 address and the browser host matches that address. Accept `localhost` over loopback. Continue requiring the exact browser origin for writes. Use the loopback URL for local startup and report the wildcard bind in structured startup logs.

## Consequences

- The broker can serve an address newly acquired through DHCP without an edit or restart. Remote browser URLs use the current private IP.
- The listener accepts connections on all IPv4 interfaces. Review contents and decisions are available to anyone who can reach a private address on that listener.
- Operators can still bind one IP when they want to limit which interface serves the Inbox.
