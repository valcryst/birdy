<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/birdy-ng-logo-dark.png">
  <img src="docs/brand/birdy-ng-logo-light.png" alt="birdy-ng" width="335">
</picture>

A web UI for BGP sessions, routing policy and RPKI on BIRD 3.3.x.

_Forked from [birdy](https://github.com/floreabogdan/birdy). BIRD 2.x is no longer maintained in this fork._

[![License: 0BSD](https://img.shields.io/badge/license-0BSD-blue.svg)](LICENSE)

<br>

<img src="docs/screenshots/dashboard.png" alt="birdy-ng dashboard" width="880">

</div>

[Overview](#what-it-is) · [Install](#install) · [Security](#security) · [Development](#development)

## What it is

birdy-ng runs on the router as a single Go binary or in a container. The dashboard
reads live session and route data from BIRD's control socket.

- **Native** generates the complete BIRD configuration from birdy-ng's database.
- **Adaptive** makes targeted edits to your existing `bird.conf` and its includes.

<table>
<tr>
<td width="50%"><img src="docs/screenshots/peer-form.png" alt="Peer editor with live BIRD-code preview"><br><sub><b>Edit a peer, watch the generated BIRD code update as you type.</b></sub></td>
<td width="50%"><img src="docs/screenshots/changes-dark.png" alt="Review and apply a candidate config"><br><sub><b>Review the diff before applying. Unconfirmed changes roll back automatically.</b></sub></td>
</tr>
<tr>
<td width="50%"><img src="docs/screenshots/peer-templates.png" alt="Peer templates: the shape of a session, kept once and linked from many peers"><br><sub><b>Peer templates: thirty IX peers change in one edit.</b></sub></td>
<td width="50%"><img src="docs/screenshots/peer-form-linked.png" alt="A peer linked to a template, inheriting its chains, limit and safeguards"><br><sub><b>A linked peer: identity is its own, the shape comes from the template.</b></sub></td>
</tr>
<tr>
<td width="50%"><img src="docs/screenshots/policies.png" alt="Composable import and export policies"><br><sub><b>Composable policy chains: import rejects, export accepts.</b></sub></td>
<td width="50%" valign="top"><br>

**Model**
- Peers with roles (upstream, IX, customer, iBGP) that drive origin tagging
- Composable import/export policy chains, RPKI ROV, RTBH, BFD
- Prefix sets, AS sets, static routes, expandable from IRR with `bgpq4`

**Observe**
- Live sessions, per-peer detail, on-demand looking glass
- Timeline of flaps and limit hits
- RPKI feed health: serial, age and ROA count per RTR session
- Alerts to Slack, Discord, email, or a webhook

</td>
</tr>
</table>

[Full feature list](docs/FEATURES.md) · [Usage guide](docs/USAGE.md)

## Read this before you install it

> [!WARNING]
> **birdy-ng is beta software.** Test it in a lab before using it on a production router.

> [!CAUTION]
> **Native mode replaces the BIRD configuration on apply.** To keep a hand-written
> configuration, choose Adaptive. Back up your configuration before the first apply.

## Install

> 📖 **Full guide:** [`docs/USAGE.md`](docs/USAGE.md) walks through installing every
> dependency, each command-line flag, and what every peer and policy knob does.

birdy-ng runs on the router, next to BIRD 3.3.x. Build it from this repository.

<details open>
<summary><b>Build from source</b></summary>

Requires Go 1.26+. The binary is static (`CGO_ENABLED=0`); SQLite is
[modernc.org/sqlite](https://modernc.org/sqlite), so there is nothing to link against.
`ng` is the default branch, so a plain clone lands on it:

```sh
git clone https://github.com/valcryst/birdy-ng.git birdy
cd birdy
CGO_ENABLED=0 go build -trimpath -o birdy ./cmd/birdy
sudo install birdy /usr/local/bin/birdy
```

Or cross-compile from your workstation and copy one file to the router:

```sh
COMMIT=$(git rev-parse HEAD)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-s -w -X github.com/valcryst/birdy-ng/internal/buildinfo.Commit=$COMMIT" \
  -o birdy ./cmd/birdy
scp birdy root@router:/usr/local/bin/birdy
```
</details>

<details>
<summary><b>Docker</b></summary>

Build the image from the repository and run it on the same host as BIRD, sharing BIRD's
control socket into the container:

```sh
docker build -t birdy-ng .

# one-time: create the database and admin account
docker run --rm -it -v birdy-data:/var/lib/birdy \
  birdy-ng \
  init --asn 64496 --router-id 192.0.2.1 --label rtr1

# run the viewer, reachable only on the host's loopback
docker run -d --name birdy --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -v birdy-data:/var/lib/birdy \
  -v /run/bird:/run/bird:ro \
  birdy-ng \
  server --bird-mode=3 --read-only --listen 0.0.0.0:8080
```

It is `--read-only` that makes this a viewer: the `:ro` on the socket mount does not stop a
process connecting to the socket. The image bundles a `bird` binary for the `bird -p` syntax
check, so make sure it matches the daemon version on the host. See
[`docker-compose.yml`](docker-compose.yml) for a Compose setup and the notes on enabling apply.
</details>

Then, on the router:

```sh
birdy doctor --bird-mode=3         # preflight: can it reach BIRD? can it write what it needs?
birdy init --asn 64496 --router-id 192.0.2.1 --label rtr1
```

`birdy init` prompts for an admin password. It reads BIRD's control socket (`/run/bird/bird.ctl` by
default), so it needs to run as a user in BIRD's group: the sample unit
([`deploy/birdy.service`](deploy/birdy.service)) runs it as an unprivileged `birdy` user in group
`bird`, with `ProtectSystem=strict`, and passes `--bird-mode=3`. Run `init` under `sudo` if you like:
it hands the database it creates to that account, so the service can write its own state. Install
the unit with `sudo cp deploy/birdy.service /etc/systemd/system/`, then enable it with
`sudo systemctl enable --now birdy`.

## Security

birdy-ng serves HTTP on all interfaces by default. Before exposing the UI, follow
[Secure deployment](docs/SECURITY.md) to restrict access and configure HTTPS or
an SSH tunnel. See [SECURITY.md](SECURITY.md) to report a vulnerability.

## Development

```sh
go test ./...
```

All addresses and AS numbers in the test fixtures (and in the screenshots above) are from the
documentation ranges of [RFC 5398](https://www.rfc-editor.org/rfc/rfc5398),
[RFC 5737](https://www.rfc-editor.org/rfc/rfc5737) and [RFC 3849](https://www.rfc-editor.org/rfc/rfc3849).

The UI is server-rendered `html/template` with `go:embed` and a little vanilla JavaScript. There is
no node build step and there will not be one.

## License

[BSD Zero Clause](LICENSE), public-domain-equivalent. Do whatever you like with it; you owe no
attribution and get no warranty.

The bundled webfonts are [IBM Plex](https://github.com/IBM/plex), copyright IBM Corp., used under the
SIL Open Font License 1.1; see [`internal/web/static/fonts/LICENSE.txt`](internal/web/static/fonts/LICENSE.txt).
That license covers the fonts only, not birdy-ng.
