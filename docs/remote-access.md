# Access an agent host remotely

Each agent host can serve its own Inbox. The browser listener binds to loopback by default.

## Direct HTTP on a trusted LAN

Set `listen.address` to the host's private IPv4 address or IPv6 unique local address.

```yaml
listen:
  address: 192.168.1.20
  port: 41871
```

Run `reviewhatch config check`, restart the server, and open the logged URL from the other device. Use the configured IP in the browser URL. Direct HTTP grants anyone who can reach the listener access to review contents and decisions, so choose this only on a trusted LAN. Keep the listener on loopback and use the authenticated proxy below when you need authentication or encryption.

## Authenticated HTTPS through a reverse proxy

Put an authenticated HTTPS reverse proxy in front of the private browser socket.

```yaml
remote:
  origin: https://remote-agents.lan
  socket: /absolute/private/reviewhatch/browser.sock
```

Use the exact browser origin, including any nondefault port. Run the proxy with access to the private socket directory and keep the agent socket private. The proxy must authenticate every request, preserve the browser Host and Origin, and overwrite `X-ReviewHatch-User` with the authenticated identity. ReviewHatch checks that identity header on the private browser socket and requires the configured Origin on browser writes.

This Caddy example uses its internal certificate authority and HTTP Basic authentication over TLS. Use a trusted certificate for your environment and supply a real hashed password through the proxy configuration or secret store. Devices must trust the CA used for the HTTPS endpoint.

```caddyfile
remote-agents.lan {
    tls internal
    basic_auth {
        joey {$REVIEWHATCH_PROXY_PASSWORD_HASH}
    }
    reverse_proxy unix//absolute/private/reviewhatch/browser.sock {
        header_up X-ReviewHatch-User {http.auth.user.id}
        flush_interval -1
    }
}
```

The Inbox uses same-origin Server-Sent Events for live updates. Allow long-lived responses through the proxy. The browser socket serves the UI and browser API. Agent registration, edit proposals, and delivery use a separate Unix socket and a per-session bearer credential.
