# Access an agent host remotely

Each agent host can serve its own Inbox. The browser listener binds to loopback by default.

## Direct HTTP on a trusted LAN

Set `listen.address` to `0.0.0.0` to keep the same configuration when the host's LAN IPv4 address changes.

```yaml
listen:
  address: 0.0.0.0
  port: 41871
```

Run `reviewrabbit config check` and restart the server. From the host, open the logged loopback URL. From another device, open the host's current private IPv4 address and configured port, such as `http://192.168.1.20:41871`. The wildcard binds every IPv4 interface and serves the Inbox on matching loopback and private IPv4 addresses. A browser bookmark still needs the host's current IP.

To bind one interface, set `listen.address` to the host's private IPv4 address or IPv6 unique local address. Direct HTTP grants anyone who can reach an allowed address access to review contents and decisions, so choose this only on a trusted LAN. Keep the listener on loopback and use the authenticated proxy below when you need authentication or encryption.

## Authenticated HTTPS through a reverse proxy

Put an authenticated HTTPS reverse proxy in front of the private browser socket.

```yaml
remote:
  origin: https://remote-agents.lan
  socket: /absolute/private/reviewrabbit/browser.sock
```

Use the exact browser origin, including any nondefault port. ReviewRabbit lowercases the host and drops an explicit `:443` to match what browsers send. Run the proxy with access to the private socket directory and keep the agent socket private. The proxy must authenticate every request, preserve the browser Host and Origin, and overwrite `X-ReviewHatch-User` with the authenticated identity. ReviewRabbit checks that identity header on the private browser socket and requires the configured Origin on browser writes.

This Caddy example uses its internal certificate authority and HTTP Basic authentication over TLS. Use a trusted certificate for your environment and supply a real hashed password through the proxy configuration or secret store. Devices must trust the CA used for the HTTPS endpoint.

```caddyfile
remote-agents.lan {
    tls internal
    basic_auth {
        joey {$REVIEWRABBIT_PROXY_PASSWORD_HASH}
    }
    reverse_proxy unix//absolute/private/reviewrabbit/browser.sock {
        header_up X-ReviewHatch-User {http.auth.user.id}
        flush_interval -1
    }
}
```

The Inbox uses same-origin Server-Sent Events for live updates. Allow long-lived responses through the proxy. ReviewRabbit serves at most 32 event streams at once and answers further streams with `503` and `Retry-After`. The browser socket serves the UI and browser API.

Pass the browser's `Sec-Fetch-Site` header through unchanged, as Caddy does by default. ReviewRabbit rejects browser API requests that the browser marks as cross-site or same-site, so another page cannot start review analysis through an image or prefetch link. Requests without the header, such as from command-line clients, are accepted. Browser request bodies are limited to 4 MiB and must arrive within 30 seconds. Agent registration, edit proposals, and delivery use a separate Unix socket and a per-session bearer credential.
