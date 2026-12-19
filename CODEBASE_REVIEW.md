# First-release code quality review

## Scope and architecture

This is a codebase-wide architecture and release-readiness pass with targeted
source review, automated checks, and regression fixes. It is not an exhaustive
security audit or a claim that every execution path has been tested. Generated
GraphQL implementations were treated as generated artifacts, not refactoring
targets.

| Area | Responsibility |
| --- | --- |
| `cmd/lynx` | Startup, service wiring, shared admin/proxy listener, auth/CSRF, configuration endpoints, shutdown, embedded UI |
| `pkg/proxy` | Reverse proxy, CONNECT/TLS MITM, certificates, modifier chains, gzip decoding |
| `pkg/proxy/intercept` | Pending request/response queues, editing/cancellation, interception filters |
| `pkg/reqlog` | Traffic capture, storage limits/redaction, search, live-update events |
| `pkg/sender` | Persisted request editing/replay, protocol-aware outbound transports, history/search |
| `pkg/proj`, `pkg/scope` | Active-project settings and scope matching |
| `pkg/db/bolt` | Project-scoped BoltDB persistence using gob encoding |
| `pkg/filter` | Search lexer/parser, expression AST and header matching |
| `pkg/api` | GraphQL schema, resolvers and HTTP transport |
| `pkg/config`, `pkg/log`, `pkg/sse` | YAML configuration, logging, event fan-out |
| `admin/src/features` | Next.js pages/features for projects, logs, interception, sender, scope and settings |
| `admin/src/lib` | Shared UI, auth/Apollo/SSE clients and request-editing helpers |

The package boundaries are generally reasonable. A wholesale rewrite or a new
service abstraction is not justified. The main weaknesses are ownership of
mutable project state and HTTP bodies, duplicated search/editing logic, and
insufficient tests at the API/UI boundaries.

## Fixed in this pass

- **Logging corrupted forwarded traffic at the storage limit.** Request and
  response bodies were replaced with only their logged prefix. Logging now
  replays the prefix followed by the unread remainder, preserving the original
  body's `Close`. Unlogged requests without an active project are not buffered.
- **CONNECT handlers leaked after tunnel closure.** `ConnNotify.Close` did not
  implement `net.Conn.Close() error`, and the listener received the embedded
  connection rather than the notifier. Notification now uses a once-closed
  channel, the actual wrapper is accepted, and listener addresses remain valid
  after accepting. The real CONNECT test now checks handler completion.
- **Gzip decoding buffered the entire expanded response and lost the upstream
  closer.** Decoding now streams, closes the upstream body, and removes the
  obsolete compressed content length. Interception/body filters can still
  buffer bodies separately; see below.
- **Response logs could follow the wrong active project.** Requests now carry
  their capture project in context; asynchronous response storage uses that ID,
  not a later global active project. Request-log settings access is synchronized,
  and response metadata is snapshotted before background persistence.
- **Clearing sender history deleted a nonexistent nested bucket.** The operation
  now clears/recreates the sender bucket under the project and remains usable
  and repeatable afterward.
- **Sender scope was missing in startup wiring.** Scope-filtered sender queries
  now receive the shared scope service rather than a nil pointer.
- **Intercepted request protocol used the wrong GraphQL representation.** The
  resolver now returns mapped enums (`HTTP11`, etc.), not wire strings
  (`HTTP/1.1`). All three supported protocols have regression coverage.
- **Invalid/abandoned filter parsing could leave a lexer goroutine blocked on
  token delivery.** Scanning now happens on demand without a producer goroutine;
  repeated reads after completion consistently return EOF. Parser EOF checks now
  use the token constant rather than the rune sentinel.
- Removed a duplicate sender response assignment, redundant response encoding in
  BoltDB, unused React imports/a callback parameter, and unused `allotment` and
  `deepmerge` dependencies with their unneeded transitive packages.
- Enabled TypeScript unused-local/parameter checks. Fixed `make check` to enable
  CGO specifically for race detection, despite the default static-build setting.

No public Go function was deleted simply because it has no in-repository caller.
Staticcheck found no remaining findings; a static import graph found all admin
source modules reachable from Next.js pages. Neither check proves all exports
are necessary for external consumers.

## Remaining priorities before release

### 1. Shared-state and body ownership — high priority

Issue #22 is implemented locally: project settings read/modify/persist/apply
operations and project Open/Close/Delete share a coordinator lock. Sender and
request-log operations take this gate only while capturing their ID, filter and
owned scope snapshot, then release all state locks before repository I/O,
interception waits or network work. A switch cannot expose partially applied
settings to those snapshots. Standalone service state remains protected by its
own mutex; filter project IDs follow the service's active project.

Operation semantics: a request belongs to the project captured when the operation
starts, even if another project opens while it is paused. Sender cloning reads
its source log with an explicit captured project ID. Responses and clones are
stored in that original project, never redirected to the newly active one. If
the original project is deleted while work is in flight, persistence may fail;
it must not fall back to the new project. Configuration of the shared gate is a
setup-only step performed by `proj.NewService`; do not rebind live services.

Scope getters/setters now copy their slices and in-flight operations retain an
independent scope. Compiled regexes and search-expression ASTs are treated as
immutable after configuration.

Issue #23 is implemented locally: interception settings and both pending queues
share a mutex. Admissions prepare/filter bodies without holding it, then validate
a settings version under the lock; a disable during preparation cannot enqueue
stale work afterward. Queue clearing closes abort channels without waiting for
receivers. Mutation resolution and removal are serialized under the same lock,
with a single buffered handoff so only one competing action can win.

Pending queues retain private snapshots, not the live forwarding objects.
`Items`/`ItemByID` return independent headers/URLs and body readers, including the
request attached to a response. Mutations hand off independent copies; caller
access during a mutation must be exclusive. Filter helpers consume caller-owned
views and close a consumed original body when replacing it with replayable bytes.
Capture failures cancel request forwarding without losing request context values.

When response interception is enabled before sending, request bodies are made
replayable for later response inspection. If interception is enabled only after
a request was sent and no `GetBody` is available, its consumed request body is
unavailable: response inspection returns metadata, never a live/closed stream.
Contexts, TLS/certificate metadata, compiled regexes and filter ASTs remain
read-only by contract. The service does not make concurrent mutation of a
caller's same HTTP object safe.

**Resource policy remains #32:** pending bodies are buffered in memory before
publication. There are still no inspection/replay body-size or queue-count caps;
this ownership fix does not claim bounded memory or solve slow body reads. No
state lock is held during body I/O or while waiting for user action.

### 2. Dependency remediation — Go and frontend production findings remediated

Issue #24 upgrades `gqlgen` from v0.14.0 to v0.17.98 and `gqlparser/v2` from
v2.2.0 to v2.5.64. The old Gorilla WebSocket v1.4.2 dependency is no longer
in the module graph. The initial GO-2024-2920 and GO-2026-6278 findings are
therefore remediated, not waived behind localhost/admin authentication.

A separate scan against Go 1.25.14 found 13 symbol-level standard-library
findings, including GO-2026-6809 in certificate verification. The minimum
build toolchain is now **Go 1.26.10**; CI, release configuration, Docker and
build documentation are aligned. `govulncheck` finds no vulnerabilities with
the upgraded dependency graph on Go 1.26.10. Go 1.25 was functionally tested
but is no longer an accepted release toolchain. Reachability reported by a
scanner is not itself proof of practical exploitation in Lynx.

Issue #25's fresh online production audit reproduced `next` (critical), `sharp`
and `source-map-js` (high), and `baseline-browser-mapping` (moderate). Compatible
Next/eslint-config-next 16.4.5 and transitive updates now produce **zero** online
production audit findings. Additional targeted development patches remove the
shell-quote critical finding and several high-severity tooling findings. Clean
installation, lint, typecheck and the ten-page static export pass.

The earlier full audit reported **42 affected development packages** (34 high,
8 moderate). The fresh #32 verification audit reports **44** (1 critical,
35 high, 8 moderate), with production still at zero; this is not release approval. Codegen/GraphQL Tools, Zod and
minimatch families need further compatibility review/remediation or an explicit
maintainer risk decision. See `docs/frontend-dependency-review.md` for versions,
exposure distinctions, completed checks and limitations. Static export does not
waive build/development exposure or establish that all findings are exploitable.

### 3. Admin boundary and token handling — implemented (#26)

Admin dispatch now validates an explicit Host allowlist and checks supplied
Origins on every method before routing/authentication, including bootstrap GETs
and SSE. Unknown origin-form hosts receive 403; CONNECT and other absolute-form
proxy destinations retain proxy semantics. Configured hosts, loopback IPv4/IPv6,
the `lynx.proxy` alias, default HTTP ports and loopback-only development origins
are defined in `SECURITY.md`. Invalid token files stop startup, and empty-token
middleware cannot authenticate an absent SSE token. Token creation is exclusive
and checks persistence errors. Non-loopback exposure remains unsafe: headers
are forgeable by non-browser clients and bootstrap is intentionally bearer-free.

Regression tests cover auth/host/origin combinations, proxy dispatch, duplicate
Origins, strict-slash redirects, actual HTTP bootstrap access and token-file
validation. Interactive browser DNS rebinding is not claimed verified.

### 4. Functional API/UI gaps

- Pending-item "Copy request to Sender" now uses an explicit interception
  snapshot mutation rather than looking up a log that may not exist yet. It
  preserves the complete request bytes/URL/headers without resolving the pending
  item, targets the project active at copy start, and leaves the source-log link
  unset. Response-phase copying requires an available complete request body;
  metadata-only sent-request views are rejected, not replayed as empty requests.
  The UI reports mutation failures. GraphQL/persistence and service regressions
  cover both phases, no preexisting log, repeated copies, ownership, missing
  items/projects, unavailable bodies, project switching and storage failures.
  Interactive copy/error/retry browser acceptance remains unverified.
- Project open/close now share an awaited Apollo store reset after a successful
  mutation, removing inactive details/pages and refreshing active observers.
  The invalid handwritten `Project.type` fragments are removed. Mutation and
  refresh failures are surfaced through the existing UI error results; project
  controls stay busy through refetch. Real Apollo client/cache regressions cover
  populated A/B/A switches, Sender responses, log lists/counts/filters, scope,
  interception settings, project active flags, inactive cache removal, closing,
  unsuccessful mutations and refresh failures. Admin tests (17), typecheck,
  lint and ten-page static export pass. Interactive browser acceptance and
  coordination of simultaneous transitions from separate clients remain outside
  this cache fix.
- Issue #29 is implemented locally: shared URL helpers retain serialized query
  escaping and preserve fragments, including fragment-only question marks. Nine
  regression tests cover delimiters, percent text, repeated keys, empty values,
  Unicode and malformed targets. Structured form-edit normalization and raw URL
  limitations are documented in `docs/development-checks.md`. Interactive
  Sender/Intercept browser acceptance remains unverified.
- Issue #30 is implemented locally: shared config validation covers load/save/API,
  strict payloads and positive body caps. Settings GET/POST return saved fields
  alongside immutable effective settings and a computed restart requirement.
  The UI displays both states and surfaces server failures. Backend tests cover
  invalid load/save/API input, concurrent access, restart/revert behavior and
  persistence failures; interactive browser acceptance remains unverified. See
  `docs/development-checks.md` for the API contract and compatibility changes.
- "Drop all" now dispatches request/response cancellation by pending phase,
  removes confirmed successes from the Apollo list, and stops on failure with a
  visible partial-completion error. Loading state resets in `finally`, including
  mutation/navigation failures. Four helper regressions cover mixed phases,
  rejected mutations, unsuccessful results and empty queues; admin tests,
  typecheck and lint pass. Interactive loading/error/retry behavior remains
  unverified. Other UI mutations/clipboard actions still need error handling.

### 5. Resource limits and lifecycle

Issue #32 is implemented: capture uses a replay-preserving lookahead to flag
actual truncation, inspection/replay bodies and decompressed Sender responses
are bounded, and repository lists enforce row/byte limits. Truncation metadata
is persisted and exposed in GraphQL/UI; explicitly partial request captures
cannot be cloned/exported. Pending queues and GraphQL input/complexity also have
explicit policies. History views use bounded pages. See `docs/resource-limits.md`
for policies, tests, cancellation semantics and historical-record limitations.
These are not a global memory/disk/concurrency guarantee; interactive browser
acceptance remains part of #38.

Issue #33 is implemented: startup/serving errors return to the CLI, listener
binding is synchronous, and Interrupt/SIGTERM/parent cancellation stop handler
and interception admission. Proxy lifetime contexts and tracked hijacks close
CONNECT and HTTP 101 connections. Accepted async response writes are registered,
drained/canceled explicitly, and errors are reported. Database closure waits for
request producers and writers; deadline failures defer closure instead of closing
a live repository. Real Unix signal, tunnel, SSE, interception, write-drain and
timeout-ordering regressions are included. See `docs/shutdown.md` for the shared
10-second budget, deferred cleanup and forced-exit limitations. Native platform/
container/browser acceptance remains separate. CA persistence is implemented in
#34 (see verification below).

### 6. Maintainability after correctness fixes

The request-log, sender and interception search evaluators duplicate substantial
logic; request editors duplicate query/header editing and HTTP-body conversions.
Extract small pure operations with common behavioral tests, not a generic
framework. Split the large resolver file along feature boundaries and move
settings handlers out of startup once their behavior has coverage. Preserve
legacy gob registration names when refactoring persisted types.

## Verification and limitations

Executed with Go **1.26.10** and Node.js **22.23.4**:

- `make check`: Go build, tests, race detector, vet, admin lint and stricter
  type-checking passed. npm installation used cached/offline packages.
- `make build` and `./lynx --version`: static UI export and real embedded Go
  binary built and the version command ran successfully.
- Staticcheck over `./cmd/... ./pkg/...` with `noembed`: passed.
- Regression coverage includes full upload/download preservation with both
  plain and gzip responses under a small log cap, project-bound response storage,
  body closure, CONNECT completion, history clearing, protocol mapping and EOF.
- Online dependency scans produced the findings above, not a clean result.

Not verified: interactive browser workflows, actual Go 1.25 execution,
Windows/macOS binaries, Docker runtime/networking, signing/publishing, or the
remaining concurrency/security scenarios. Do not equate successful builds and
current tests with release approval.

### Issue #22 follow-up verification

Before the fix, new regression tests reproduced lost concurrent settings updates,
cloning across mismatched projects, and requests changing their log project after
an inner modifier returned. Focused race tests also reported unsynchronized
Sender/project state access. The fix adds coverage for serialized settings,
concurrent project switching, Sender state access, explicit-project cloning,
in-flight send persistence, scope ownership, and query admission during a partial
project transition. GitHub status remains In review until the local changes are
reviewed and merged; this is not a claim that the release blockers are all fixed.

### Issue #23 follow-up verification

Before the fix, tests reproduced shared pending-body/header mutation, stale
admission after disabling during body preparation, and settings data races.
Regression coverage now includes concurrent request/response views and API
serialization during forwarding, competing clear/cancel/forward actions,
response overrides, body closure/capture errors and response-phase inspection
of a request already consumed by Transport. The real proxy integration test
now approves both phases of a POST and verifies the sent/logged/replayed bodies.
Focused race tests were repeated 20 times. This work remains local and in review;
interactive browser and resource-limit behavior are not claimed verified.

### Issue #43 — HTTP protocol upgrades

A local integration regression reproduced a `502` instead of the expected `101`
when response logging was active. Ordinary body capture replaced the upgraded
bidirectional stream with a read-only body; interception also consumed/closed
it, and gzip handling could try to decode protocol bytes as an HTTP document.

These paths now recognize `101 Switching Protocols`. Decompression and response
interception bypass it (including explicit response overrides); logging/parser
paths retain handshake metadata only, without reading, closing or replacing the
live stream. Request-phase interception remains available. The README documents
that upgraded messages/WebSocket frames are not captured or editable and that
a handshake's zero logged body size does not measure stream traffic.

Regression coverage uses real TCP connections and a local HTTP upgrade server,
with a greeting and repeated client-to-server/server-to-client exchanges. The
27-case matrix covers logging with/without an active project, response settings
and explicit overrides, request-phase approval, gzip headers, client closure,
proxy-context cancellation and upstream closure. Unit tests check untouched
stream ownership, write capability, metadata/redaction/project ownership and
standalone response parsing. This is transport-level upgrade coverage, not an
interactive browser or WebSocket frame-protocol conformance test. Resource
limits (#32), CA onboarding (#44) and review/merge remain separate release work.

### Issue #24 — dependency and GraphQL compatibility verification

The parser-only upgrade was not source-compatible with gqlgen v0.14.0, so the
runtime and generated executable code were upgraded together. The GraphQL
schema is unchanged. Generation now preserves handwritten resolvers and the
existing generated model/JSON shape. Repeated generation leaves code and module
files unchanged. Explicit HTTP-server configuration preserves the existing POST
transports, query cache, introspection and automatic persisted queries without
calling gqlgen's deprecated example server constructor.

HTTP-level tests cover project creation/opening, settings/filter ASTs, scope
regex scalars, stored request/response logs, Sender clone/edit/query, intercepted
request query/edit, enums/IDs/URLs/timestamps, named operations, fragments,
variable defaults, directives, malformed input and persisted-query cache replay.
They reopen BoltDB and also load a synthetic database created by the actual
pre-upgrade commit 974aee5 (fixture provenance is in `pkg/api/testdata/README.md`).
A pre-existing Sender protocol conversion bug discovered by these tests now
returns the validated GraphQL enum rather than its HTTP wire string.

The Go 1.26 baseline also deprecates `ReverseProxy.Director`. The proxy uses
`Rewrite` instead, retaining raw query bytes (including malformed query syntax)
before applying trusted interception edits. Regression tests verify that client
hop-by-hop nominations cannot strip middleware-added headers, incoming spoofed
Forwarded/X-Forwarded headers are stripped and query edits remain effective.
The full HTTP upgrade matrix still passes on this modifier order.

The complete race suite passes on Go 1.26.10 and Go 1.27.3; the former Go 1.25.14
baseline also passed functional/race tests before being rejected by its separate
standard-library scan. The vulnerability CI job is blocking again and the build
matrix targets Go 1.26/1.27 with current patch releases. Interactive browser
workflows, remote CI execution, container runtime/platform builds and frontend
advisory remediation are not claimed verified by this change. The later #45
lint-tool/policy migration is recorded below; hosted execution still needs
verification.

### Issues #26 and #34 — admin boundary and CA persistence verification

Local changes reject hostile admin Host/Origin values before token bootstrap or
routing redirects, fail closed on invalid token files and preserve the expected
Bearer/SSE authentication paths. CA creation now occurs only when both files are
absent, uses exclusive creation and checks short writes, sync and close errors.
It preserves existing/incomplete material rather than silently rotating the CA.
Tests cover create/reload, malformed/partial existing pairs, surviving valid
files, dangling symlinks, concurrent creators, interrupted publication and
injected write/sync/close failures. Partial files intentionally require operator
recovery; this is not an atomic two-file or power-loss-durability guarantee.

Verification: full `go test -tags noembed ./cmd/... ./pkg/...`, full
`CGO_ENABLED=1 go test -race -tags noembed ./cmd/... ./pkg/...` and
`go vet -tags noembed ./cmd/... ./pkg/...` pass on Go 1.26.10 and Go 1.27.3.
Focused admin/token/CA race tests also pass 20 repetitions on Go 1.26.10.
Browser automation, hosted CI, cross-platform filesystem behavior and the
remaining release blockers are not verified by these checks. Subsequent #45
lint-policy and #25 dependency-audit work is recorded below. Hosted CI and
release acceptance remain separate from these local verification results.

### Issues #45 and #25 — lint and dependency remediation

Reproduced all 35 hosted v1 Go lint diagnostics, plus two findings in the local
admin/CA changes. golangci-lint v2.15.0/action v9.3.0 now use a v2 explicit policy;
CI compiles the linter separately with each supported Go matrix lane. A Go
1.26-built linter panicked on the Go 1.27 stdlib during verification, so using
matching build/analyzed toolchains is tested behavior, not an assumed fix.
`make lint-go` reproduces the pinned invocation from source.

Integer loops and type assertions are corrected, tests close their owned
response readers, fixture extraction is bounded, and stale suppressions are
removed. Production forwarding/snapshot handoffs and pending cancellation
contexts retain narrow documented exceptions. The `__schema` wire tag, raw query
handling and live upgrade streams are preserved. Newer lint test-literal and
in-memory request-construction rules have explicit scoped policies. See
`docs/development-checks.md` for the diagnostic inventory and coverage changes.

Full Go tests, race tests and vet pass on Go **1.26.10** and **1.27.3**, including
GraphQL/legacy-database and all HTTP-upgrade integration cases. golangci-lint
v2.15.0 reports **0 issues** when built/run separately with each compiler.
Frontend clean installation, lint, typecheck, online production audit and static
export pass on Node.js **22.23.4**. Full frontend audit residuals and release
conditions are in `docs/frontend-dependency-review.md`; the production gate is
not a full-development-graph security clearance.

Hosted CI, interactive browser acceptance and cross-platform runtime checks
remain outstanding. Nothing here records a passing hosted job or closes #45/#25;
publication alone does not establish release readiness. `make build` also succeeds
with Go 1.26.10, producing the real embedded static UI/binary, and
`./lynx --version` reports the dirty development version without starting services.

### Issue #30 — configuration state and validation follow-up

Local verification on Go **1.26.10** and Node.js **22.23.4**: `make check` passes
(Go build/tests/race/vet, clean frontend install, lint/typecheck and nine URL
regression tests); `make lint-go` reports **0 issues**; the ten-page admin static
export and `git diff --check` pass. Backend settings coverage includes load/save
validation parity, unknown/duplicate YAML fields, omitted YAML defaults, API
unknown/trailing/non-object/oversized input, invalid types/values, disk failures,
concurrent API access, every restart-relevant field, saved/effective separation,
reverting and simulated restart. No interactive browser acceptance, hosted CI of
these local changes, external-editor synchronization or atomic persistence is
claimed. Clean npm installation still reports the separately tracked **42**
development dependency findings (8 moderate, 34 high); no audit remediation was
attempted as part of this configuration issue.

Final #30 review also releases the settings persistence lock before response
serialization; a paused-writer regression verifies another API client can still
read settings. Effective redaction headers have a dedicated caller-ownership
regression. Focused settings/config race tests pass 10 repetitions on Go 1.26.10.
Full backend build/tests/race/vet and pinned lint pass on both Go **1.26.10** and
**1.27.3**; admin tests/lint/typecheck/static export pass again. Hosted verification
for the resulting commit must be checked after publication.
