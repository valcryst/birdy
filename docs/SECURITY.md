# Secure deployment

- [Network access and HTTPS](#network-access-and-https)
- [IP allow-list and metrics](#ip-allow-list-and-metrics)
- [Allowed host names](#allowed-host-names)
- [Reverse proxies](#reverse-proxies)
- [Database and passwords](#database-and-passwords)
- [Read-only mode and audit log](#read-only-mode-and-audit-log)
- [Reporting a vulnerability](../SECURITY.md#reporting-a-vulnerability)

## Network access and HTTPS

birdy-ng listens on `0.0.0.0:8080` and serves HTTP by default. Over HTTP, login
credentials and session cookies travel in cleartext. For remote access, use
HTTPS (`--tls-cert` and `--tls-key`, TLS 1.2+) or bind to loopback and use an SSH
tunnel:

```sh
# On the router:
birdy server --bird-mode=3 --listen 127.0.0.1:8080

# On your workstation:
ssh -L 8080:127.0.0.1:8080 router
```

Then open `http://127.0.0.1:8080` on your workstation.

## IP allow-list and metrics

Set permitted client IPs or ranges in **Settings → Access control**. Until you
set the list, any client can connect. Once set, birdy-ng closes connections from
unlisted addresses without sending a response. Loopback is always allowed.

The unauthenticated `/metrics` endpoint returns HTTP 403 while the allow-list
permits all clients. Once the list is restricted, permitted clients can scrape it.

## Allowed host names

For browser requests, birdy-ng accepts IP addresses, `localhost`, and names you
add in **Settings → Access control → Allowed host names**. This protects against
DNS rebinding. To set up access by name, connect by IP or through an SSH tunnel
first.

## Reverse proxies

The IP allow-list and login rate limits use the TCP peer address. Behind a reverse
proxy, that is the proxy's address. Enforce client access and rate limits at the
proxy. Add the public host name to **Allowed host names**, or configure the proxy
to send `Host: 127.0.0.1`.

## Database and passwords

The SQLite database stores BGP MD5 passwords in cleartext because BIRD needs
them in that form. Protect the database and its backups as you would `bird.conf`.
The peer form leaves existing passwords blank, and config diffs mask them.

## Read-only mode and audit log

Start birdy-ng with `--read-only` to view live state without granting it write
access through the UI. The timeline's audit log records operator actions such
as peer and policy edits, applies, and rollbacks, with the account that made them.
