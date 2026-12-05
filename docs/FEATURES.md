# What works today

**Observe**
- Live dashboard of every BIRD protocol, split into BGP sessions and infrastructure
- Per-peer detail: BGP state, channels, import limits, and the raw control-socket output
- Route browser per session — imports, exports, and what was rejected on export
- On-demand looking glass (`show route for …`)
- Ping and traceroute from the router itself (on when those tools are installed) — a reachability
  looking glass to go alongside the route one
- Timeline of session transitions, flaps, and prefix-limit hits — interleaved with an audit trail of
  operator actions: who changed which peer or policy, and every config apply or revert
- Alerts to any number of destinations — Slack, Discord, email (SMTP), or a generic JSON webhook —
  when a session drops, recovers, flaps, hits its limit, or a config is applied/reverted; with
  per-destination event filtering and repeat-suppression
- An alert when BIRD itself becomes unreachable — the one failure session alerts can't catch
- A config-drift alert when `bird.conf` changes outside birdy-ng — a hand edit, a `birdc` reconfigure, or a
  revert birdy-ng did not perform
- Route-count history charts, on the dashboard grid and per peer, from samples birdy-ng records itself —
  no Prometheus or Grafana needed to see when a session started leaking. Hover one and it names the
  point under the cursor: how many routes, and when
- A Prometheus `/metrics` endpoint (on once the access list is narrowed) and a public `/healthz` probe
- Login rate-limiting (a per-client lockout, IPv6 counted per /64, and a router-wide budget that never
  locks out loopback), DNS-rebinding protection (an allowed-host-name list), and a downloadable off-box
  backup bundle
- Live BIRD-code preview on every editor: the generated config updates as you type, before you save
- Every table paginated with numbered pages — the route browsers, the timeline, the apply history, and
  each library list
- Stable or development update tracking in the panel, with the installed build and available upstream
  release or commit shown without allowing the privileged web process to self-update
- Read-only multi-instance dashboard targets, selected from the top bar and authenticated with a
  dedicated dashboard token; configuration actions stay on the local router
- A collapsible, contextual navigation shell; keyboard command palette; saved dashboard filters and
  columns; and an explicit local/remote router indicator
- A per-user theme saved on your account, not the browser, so it follows you across machines:
  **light / dark / system** mode plus an accent colour — Green, Ocean, Violet, or Amber

**Model**
- Peers with roles (upstream, IX peer, customer, iBGP), which drive automatic origin tagging
- Guided peer profiles for transit, IX route-server, bilateral/PNI, customer, and iBGP sessions.
  Profiles fill conservative transport and limit defaults but never choose export policy, save, or apply.
- Disable a session from the peers list: it renders BIRD's `disabled`, so BIRD stops connecting
  entirely — and birdy-ng reads that back as *disabled*, not as a session that failed
- iBGP with next-hop-self and route reflection; AS-path prepending, export communities, one-click
  drain (RFC 8326 graceful shutdown), and BFD per peer
- Composable import and export policy chains that can match communities, rather than one policy per
  session; clone a peer to make another of the same shape
- **Peer templates** — the shape of a session (chains, limits, safeguards, transforms) kept once and
  linked from any number of peers; save the template and every linked peer is rewritten, reviewed on
  the Changes page like any other edit. Rendered as BIRD's own `template bgp` with each linked peer
  declared `from` it
- A library of prefix sets, AS sets, and static routes — both set kinds can be expanded from an IRR
  AS-SET with `bgpq4` (used automatically when installed), and kept current on a schedule (never
  auto-applied)
- Seed peers from the running BIRD — scaffold the model from the sessions BIRD already runs, so adopting
  a router is a review-and-import rather than re-typing every session by hand
- RFC 7999 customer blackhole (RTBH); PeeringDB lookups on the peer form
- BMP monitoring stations (RFC 7854) — stream every session's pre- and post-policy RIB to a collector
- Bogon prefixes and bogon ASNs, editable, in Settings
- RPKI: RTR servers and per-policy validation (log-only or drop-invalid). The dry run says how many
  routes BIRD is tagging invalid right now — **the number you would drop by enforcing** — and lists
  them; a table shows every import policy, whether it validates, and which peers ride on it. Each RTR
  session shows its serial, how long that serial has stood still, and the ROAs it holds (also on
  `/metrics`), so a feed that is connected but stale is visible, and it can be restarted from there.
  The highest RTR version can be pinned per server, for a cache that will not negotiate down
- A raw config block for everything birdy-ng does not model, checked by `bird -p` before it saves

**Preview and apply**
- The whole candidate `bird.conf`, rendered from the model, with a syntax check via `bird -p`
- A unified diff against the running config
- A four-stage readiness summary for rendering, syntax, policy review, and apply state
- A linter for what `bird -p` cannot catch: route leaks, sessions that would accept nothing,
  unreachable filter branches, an RTR server nobody validates against
- **Apply** (when not read-only): back up the current file, write the new one, `configure check` on
  the daemon, then `configure [soft] timeout` — BIRD holds the new config with an armed auto-revert.
  Confirm within the window to keep it; do nothing and BIRD reverts on its own. Soft reload re-runs
  filters without bouncing sessions.
- **The authorship guard**: birdy-ng stores a hash of what it wrote and refuses to overwrite a
  `bird.conf` it did not author. A hand-managed file must be explicitly adopted (which backs it up).
- **Apply history**: every applied config is kept — browse it, diff any version against what is
  running, and re-apply an old one (the emergency-rollback path). `birdy doctor` checks readiness.

For apply to work, birdy-ng needs write access to `bird.conf` and its directory, and `--bird-conf` must
be the same path BIRD was started with (`bird -c`). Passwords go to disk (BIRD needs them) but are
still masked everywhere in the browser.
