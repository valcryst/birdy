# Security Policy

birdy-ng is beta software that manages BGP (a router's control plane) and its database
stores **BGP MD5 session passwords in the clear** (BIRD needs them that way). Please treat
a security report here as you would for any infrastructure tool.

## Reporting a vulnerability

**Please report privately. Do not open a public issue for a security problem.**

Use GitHub's private vulnerability reporting: on the repository's **Security** tab, click
**Report a vulnerability** ([Security Advisories](https://github.com/valcryst/birdy-ng/security/advisories/new)).
This opens a private channel with the maintainer.

Please include:

- the birdy-ng version (`birdy version`) and the BIRD version,
- what you found and how it can be reproduced,
- the impact you think it has.

## What to expect

This is a personal project maintained on a best-effort basis. There is **no SLA, no bounty,
and no guarantee of a fix or a timeline.** Reports are read and taken seriously, and a fix
will be made when one is warranted and practical. Coordinated disclosure is appreciated: give
a reasonable window before publishing details.

## Scope and non-issues

[Secure deployment](docs/SECURITY.md) covers the default listener, access
controls, metrics, and storage of BGP MD5 passwords.

Login throttling counts attempts before checking the password. It keys IPv6
clients by /64 and runs at most two checks at once. A router-wide budget limits
guesses from many addresses and exempts loopback and recently signed-in clients.
Host name checks apply to browser requests. Instance-token reads and metrics
scrapes without browser Fetch Metadata are exempt.

Reports that amount to "you can do damage if you already have the birdy-ng database, the login
cookie, or root on the router" are out of scope: those are equivalent to already controlling
the router.

## Supported versions

Only the latest release (and `main`) is supported. There are no backports.
