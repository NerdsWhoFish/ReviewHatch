---
title: Remote access
description: Open the ReviewRabbit Inbox from a phone or another computer.
order: 3
---

The default address is `http://127.0.0.1:41871` on the agent host. Choose a private LAN listener or an authenticated HTTPS proxy when you need access from another device.

## Trusted LAN

Set the listener to the host's private LAN address. To bind every IPv4 interface, use `0.0.0.0`.

```yaml
listen:
  address: 0.0.0.0
  port: 41871
```

Run `reviewrabbit config check` and restart the server. Open the host's current address and port from the other device, for example `http://192.168.1.20:41871`. Direct HTTP lets anyone who can reach an allowed address see reviews and make decisions. Use this option only on a trusted LAN.

## Authenticated HTTPS

Place an authenticated reverse proxy in front of ReviewRabbit's private browser socket. Set the exact origin you will open in the browser.

```yaml
remote:
  origin: https://reviews.example.net
  socket: /absolute/private/reviewrabbit/browser.sock
```

The proxy must authenticate every request, preserve the browser Host and Origin, and overwrite `X-ReviewHatch-User` with the authenticated identity. It also needs to support long-lived Server-Sent Events for live updates. Keep the separate agent socket private.

[See the proxy configuration and Caddy example]({{ site.repository_url }}/blob/main/docs/remote-access.md#authenticated-https-through-a-reverse-proxy)
