# Security Policy

Lynx is a MITM HTTP proxy and traffic-interception toolkit for authorized
security testing. Because of what it does — decrypt and store TLS traffic,
run a local web UI with an admin API — its own security posture matters more
than a typical CLI tool's. This document describes how to report a
vulnerability and what Lynx does and does not protect against.

## Reporting a vulnerability

Please report security issues through
[GitHub Security Advisories](https://github.com/lorenzocamilli/lynx/security/advisories/new)
for this repository ("Report a vulnerability" under the Security tab). This
keeps the report private until a fix is available, and does not require an
email exchange.

Do not open a public issue for a security report.

We aim to acknowledge new reports within 5 business days. Lynx is currently
maintained by a single maintainer, so response times outside that window are
possible — a report left unacknowledged for longer is not being ignored.

## Supported versions

Lynx has not yet cut a `v1.0.0` release. Until then, only the default branch, `dev`,
receives fixes. Once versioned releases begin, security fixes will target the
latest minor release line, following semver.

## Threat model

### What Lynx trusts, and why

- **Network exposure.** The admin server (UI, GraphQL API, and proxy control
  plane) binds to `127.0.0.1` by default. This is a deliberate boundary: Lynx
  assumes a single local operator, not a multi-user or network-exposed
  service. The Settings UI lets you rebind to `0.0.0.0` and shows a warning
  when you do — doing so removes the localhost boundary and is not a
  supported deployment model.
- **Admin token.** A 32-byte random token is generated on first run and
  stored at `~/.lynx/token` (mode `0600`). It is also printed to the
  console log at startup, so it's visible without a second command — if you
  redirect Lynx's stdout to a persisted or shared log file, the token will be
  written there too; avoid doing so, or rotate the token (delete
  `~/.lynx/token` and restart) if you do. All `/api/*` routes require
  `Authorization: Bearer <token>` except `GET /api/token` and
  `GET /api/ca.crt`, which serve values that are already protected by the
  localhost bind (the token bootstrap endpoint) or are meant to be public
  (the CA certificate, not its key). `/api/events` (Server-Sent Events)
  accepts the token as a query parameter, compared with
  `crypto/subtle.ConstantTimeCompare`, since `EventSource` cannot set request
  headers. Existing token files must contain exactly 64 hexadecimal characters
  (surrounding whitespace is allowed); empty, malformed or partially written
  files stop startup rather than silently rotating the token. Remove an invalid
  token file only when you intend to generate a new token on restart.
- **Admin Host/origin boundary.** Admin requests require an explicit allowed
  Host: `localhost`, `127.0.0.1`, `[::1]`, or the configured non-wildcard bind
  host, at the configured port. Port 80 may be omitted when configured. The
  `lynx.proxy` alias is also accepted at port 80 or the configured port, including
  absolute-form navigation through the proxy. Machine hostnames are not
  implicitly trusted; configure the bind hostname if you need one. Wildcard
  binds (`0.0.0.0`/`::`) do not allow arbitrary Host values or local network IPs.
  Unrecognized origin-form requests are rejected, not forwarded as proxy traffic.
  CONNECT and absolute-form requests to other destinations still use the proxy.
- **CSRF and bootstrap reads.** On **every admin method**, including token
  bootstrap and SSE GETs, a supplied Origin must be an HTTP origin for one of
  those allowed authorities. Opaque (`null`), empty or multiple Origin values
  are rejected. Origin-less CLI requests and same-origin navigation remain
  supported. With a loopback bind only, HTTP origins for `localhost`, `127.0.0.1`
  and `[::1]` at port 3000 are also trusted for the Next.js development proxy.
  Run only trusted local development services on that port. Checks happen before
  routing/redirects and token disclosure. These are browser protections against
  hostile sites/Host values, **not** protection from a remote client that can
  forge headers: non-loopback exposure still discloses the bootstrap token and
  is unsupported on shared/untrusted networks.
- **CA private key.** On first run, Lynx generates a self-signed CA
  (`~/.lynx/lynx_key.pem`, mode `0600`, in a `0700` directory) used to mint
  per-host leaf certificates on the fly for MITM interception. **Anyone with
  read access to this key can impersonate any HTTPS site to any client that
  trusts this specific CA.** In practice that trust only extends to systems
  where you've deliberately installed Lynx's CA certificate (typically only
  your own browser/OS trust store, for your own testing) — the key is not
  useful against third parties unless they were separately tricked into
  trusting it. Treat this file like an SSH private key: back it up carefully
  if at all, and never share it. Creation is exclusive and checks writes, file
  sync and closes. If either CA file exists but its partner is missing/invalid,
  startup fails closed instead of regenerating the CA. After an interrupted
  creation, restore the original matching pair from a trusted backup. If no
  recoverable pair exists, remove both files deliberately and restart to create
  a new CA, then replace the old trust-store entry on every affected client.
  Do not remove a surviving key casually: regeneration changes the trusted CA.
  Two separate files are not an atomic filesystem transaction; partial files
  may remain after a write failure or crash. No automatic rollback/repair or
  power-loss durability of directory entries is promised.
- **Captured traffic storage.** All proxied requests/responses are stored in
  `~/.lynx/lynx.db` (BoltDB) **in the clear** by default, including headers
  and bodies. `RedactHeaders` (Settings → Application) lets you mask specific
  headers (e.g. `Authorization`, `Cookie`) before storage, but this is
  **opt-in, not the default** — the default favors capturing traffic
  faithfully for pentest/bug-bounty workflows. If you're testing targets that
  return sensitive data (tokens, PII) and don't need it retained verbatim,
  configure redaction. There is currently no at-rest encryption for the
  database file itself; treat `~/.lynx/` with the same care as the CA key.
  Each proxy-captured request/response body defaults to a 10 MiB stored prefix
  (`maxBodyBytes` in `config.yaml`); truncation is flagged for new captures.
  Inspection/replay and queries have separate limits; see
  [`docs/resource-limits.md`](docs/resource-limits.md). These are not a global
  memory/disk quota: bodies under the cap are still stored verbatim unless
  redacted, and raising the capture setting increases resource use.

### Upstream TLS verification

Both the forward proxy and Sender verify upstream TLS certificates against the
system trust store, including the target hostname. Sender no longer silently
accepts untrusted, expired or hostname-mismatched certificates. This applies to
both its HTTP/1.x and HTTP/2 transports. For authorized testing of private-CA
targets, configure the operating system trust store (or Go's `SSL_CERT_FILE` /
`SSL_CERT_DIR` on supported Unix platforms) before starting Lynx. Trust only
certificates you have independently verified. There is no UI verification-bypass
switch. Installing Lynx's interception CA in a browser is a separate operation:
it makes the browser trust Lynx, not Lynx trust an upstream target.

### Out of scope

- **A fully compromised local machine.** If an attacker already has code
  execution as the same OS user running Lynx, they can read the admin token,
  the CA key, and the traffic database directly — no vulnerability in Lynx
  changes that. This is the same threat model as any local dev tool that
  stores secrets on disk.
- **Misuse against unauthorized targets.** Lynx is built for testing systems
  you are authorized to test. Using it to intercept traffic you don't have
  permission to intercept is a legal and ethical issue, not a Lynx security
  bug.

### Go dependencies and build toolchain

The former `gqlparser` denial-of-service finding (`GO-2024-2920`) is remediated
by the gqlgen/parser upgrade in issue #24. The same upgrade removes the old
Gorilla WebSocket dependency associated with `GO-2026-6278`. Go vulnerability
scanning is a blocking CI check, not an accepted-risk exception.

Build with **Go 1.26.10 or newer**, using current security patches for a
supported Go release. A scan of Go 1.25.14 still reports standard-library
findings, including `GO-2026-6809` in certificate verification (fixed in
1.26.10); passing unit tests does not make that older toolchain appropriate
for release. The minimum is enforced in `go.mod`, and release/Docker builders
are aligned with it.

A clean dependency scan is point-in-time evidence, not a security guarantee.
The online frontend production audit is clean after the #25 upgrades,
but the full development dependency graph still has findings; see
[`docs/frontend-dependency-review.md`](docs/frontend-dependency-review.md) for
scope, versions, residual risks and release conditions. Static export is not a
waiver for build/development tooling vulnerabilities. Broader release hardening
remains tracked in `CODEBASE_REVIEW.md` and the release roadmap.

### Cryptographic choices

- **CA and leaf certificates use RSA-2048**, not ECDSA. This is a deliberate
  compatibility choice, not an oversight: RSA CAs remain more broadly
  accepted by older OSes, embedded devices, and some scanning/pentest
  tooling that a security researcher's target environment might include.
  Switching to ECDSA P-256 would also invalidate every already-installed
  Lynx CA certificate for existing users (a new algorithm means a new
  keypair). This will be revisited if RSA-2048 is ever deprecated as
  insufficient, but it is not currently considered weak.
- **Leaf certificate serials** are drawn from `crypto/rand` over a 160-bit
  range and are not tracked for reuse across issuances. See the comment on
  `MaxSerialNumber` in `pkg/proxy/cert.go` for the collision-probability
  reasoning.
- **SHA-1** appears once, to derive a certificate's `SubjectKeyId` per
  RFC 5280 §4.2.1.2 — a non-cryptographic identifier field, not used as a
  security primitive.
