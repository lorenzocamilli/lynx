# Go lint policy and reproduction

## Toolchain and invocation

Use a current supported Go patch release (minimum Go 1.26.10). CI tests Go 1.26
and 1.27 and now lints both lanes. The pinned combination is:

- golangci-lint **v2.15.0**, v2 configuration schema;
- golangci-lint-action **v9.3.0**, pinned to commit
  `ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a`;
- `install-mode: goinstall`, compiling the linter with the lane's Go compiler;
- explicit `./cmd/... ./pkg/...` targets and the `noembed` build tag.

Reproduce from the repository root:

```bash
go version
GOTOOLCHAIN=local make lint-go
# Or install once, using the same compiler as the code being analyzed:
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
golangci-lint version
golangci-lint config verify
golangci-lint run --timeout=5m ./cmd/... ./pkg/...
```

For explicit version selection, set `GOTOOLCHAIN=go1.26.10` or
`GOTOOLCHAIN=go1.27.3` on `make lint-go`. Rebuild an installed linter after
switching Go toolchains. A v2.15.0 binary compiled with Go 1.26.10 **panicked**
when analyzing the Go 1.27 standard library; independently compiling it with
Go 1.27.3 fixes that incompatibility. `GOTOOLCHAIN=local` in CI prevents silent
compiler upgrades. Update the tool version in both Makefile and workflow when
changing policy.

## Migration and coverage

Issue #45's original 35 hosted diagnostics were reproduced using v1.64.8 built
from source with Go 1.26.10. That run also found two diagnostics in the local
#26/#34 changes (`gofumpt` and `noctx`). The old linter did run: it was incorrect
to characterize those hosted diagnostics as an installation/startup failure.

The v2 configuration makes the former enabled v1 preset expansion explicit,
with `default: none` to prevent new tool defaults silently changing coverage.
`errcheck`, `govet`, `ineffassign` and `unused` remain enabled. The old
`gosimple`/`stylecheck` checks are consolidated into v2's `staticcheck`.
`gomodguard` becomes `gomodguard_v2`. Formatting remains checked with gci,
gofmt, gofumpt and goimports; formatter settings are in the v2 section.
The former deliberately disabled opinionated linters remain unselected, not
replaced by an enable-everything policy. Generated-code/default false-positive
exclusions are preserved by the migration; security analysis is not disabled.

The initial mechanically migrated v2 config reported 120 diagnostics, not an
automatic clean result. In particular, newer goconst counts test strings and
newer noctx also checks in-memory httptest construction and TLS handshakes.
The final explicit policy and source fixes are:

| Finding | Treatment |
| --- | --- |
| 18 integer loops | Use integer ranges; retain indexes where actually used. |
| 2 unchecked type assertions | Check Hijacker/filter literal types in tests. |
| 10 body-close diagnostics | Tests close returned bodies. Three production snapshot/forwarding handoffs and one integration channel handoff have line-scoped ownership explanations. Never close a forwarded/upgraded stream just to satisfy lint. |
| 2 contained contexts | Line-scoped exceptions: pending queue records retain originating cancellation until resolution. |
| Repeated literals | Name the shared production loopback literal; ignore test literals when counting duplicates. Tests retain readable protocol/fixture values without inflating production counts. |
| G110 fixture extraction | Bound the 64 KiB synthetic database fixture to 1 MiB, reject overflow and check write/close errors. This is not evidence of a production decompression exploit. |
| `__schema` JSON tag | Keep the required introspection wire name with a line-scoped style exception. |
| noctx | Real HTTP requests use context. Only in-memory `httptest.NewRequest` diagnostics are excluded in test files. The #33 tunnel lifecycle now supplies context-aware TLS handshakes and removes that earlier noctx exception. |
| Stale suppressions | Remove unused gosec/unparam directives; retain unused-suppression analysis. |

The #33 service-owned proxy/persistence contexts have line-scoped `containedctx`
explanations. Its deferred teardown has a line-scoped G118 exception: cleanup must
outlive canceled requests before repository closure. Security checks remain
enabled; the caller-facing shutdown deadline does not falsely imply that blocked
I/O has completed.

The SHA-1 exception is restricted to `pkg/proxy/cert.go`: it derives an X.509
SubjectKeyId, not a certificate signature. Existing unused-parameter policy for
interface conformance is retained. No package-wide bodyclose, containedctx,
noctx, tagliatelle or gosec disable was added. All findings remain blocking;
CI does not use `continue-on-error` or new-issues-only filtering.

## Verification status

Local v2.15.0 lint passes when separately compiled/run with Go 1.26.10 and
Go 1.27.3. Full functional/race/vet runs and the upgrade/legacy database tests
are recorded in `CODEBASE_REVIEW.md`. Hosted CI must still run after review and
publication: a local pass does **not** satisfy #45's passing-hosted-job criterion.
The Admin audit gate is separate from Go lint.

### Hosted verification follow-up

Hosted runs for commit `aa588275ae9c773aa871a3bb2a720b00919e7647` now pass:
[Lint 41916443633](https://github.com/lorenzocamilli/lynx/actions/runs/41916443633)
(Admin and both Go lanes),
[Build and Test 41916443342](https://github.com/lorenzocamilli/lynx/actions/runs/41916443342)
and [CodeQL 41916443343](https://github.com/lorenzocamilli/lynx/actions/runs/41916443343).
This supersedes the pending-hosted-verification note above for that commit only;
it is not release acceptance or a passing hosted run of subsequent edits.

## Admin query editing regression checks (#29)

Run `cd admin && npm test` for the Node test runner against the actual TypeScript
URL helpers, compiled with the existing TypeScript dependency. No test runtime
package is added. Run `npm run lint`, `npm run typecheck` and `npm run export`
separately. The test command is also part of `make check` and the admin CI job.

Sender and Intercept both use `queryParamsFromURL` and `updateURLQueryParams`.
Their query editor follows these rules:

- The first literal `#` begins the fragment; only a `?` before it starts a query.
  Editing preserves the path and entire fragment verbatim, even for relative or
  malformed URL targets; no absolute-URL validation or normalization is applied.
- Editor cells contain decoded text. `URLSearchParams` decodes/encodes once,
  preserves repeated-key order and empty values, and escapes delimiters in keys
  and values. Serialization is never decoded afterward.
- Structured edits normalize form encoding: spaces become `+`, literal plus
  becomes `%2B`, bare keys become `key=`, and escape spelling may change.
  Malformed percent escapes are tolerated as text; invalid UTF-8 becomes U+FFFD
  when decoded. Thus the structured editor is not a byte-exact malformed-query
  editor. Use the URL field directly when exact raw query bytes are required.
- Empty-key editor rows remain placeholders and are omitted on serialization,
  preserving the existing UI convention. An empty query is removed; an empty
  fragment delimiter is retained.

Nine regression cases cover escaped delimiters/percent text, fragments, repeated
keys, empty values, Unicode, malformed input and placeholder rows. These are
shared-helper tests, not interactive browser acceptance of either editor.

## Application configuration contract (#30)

`Config.Validate` is shared by YAML loading, saving, and the settings API:

- `host`: an ASCII hostname or unbracketed IP address (IPv4/IPv6), without a
  port, URL scheme, path or whitespace. Validation does not resolve DNS or
  guarantee that binding will succeed. Non-loopback binding remains unsafe;
  see `SECURITY.md`.
- `port`: integer from 1 through 65535.
- `maxBodyBytes`: positive int64 byte count per logged body. Zero/negative values
  are invalid, not an unlimited-capture option. This is a logging limit, not an
  interception-memory or forwarded-traffic limit (#32 remains separate).
- `logLevel`: exactly `debug`, `info`, `warn`, or `error`.
- `redactHeaders`: valid HTTP header names; an empty list disables redaction.

Missing YAML fields inherit defaults. Unknown/duplicate YAML fields and invalid
values now fail startup with an error rather than being ignored. Invalid saves
are rejected before touching the existing configuration file. This intentionally
also rejects formerly accepted unsupported log levels and malformed values.

`GET /api/settings` reads the saved configuration file, not the startup copy.
`POST /api/settings` replaces it with a complete config JSON object (all fields
except `redactHeaders` are required). It rejects unknown fields, non-object or
trailing JSON, invalid types/values, and bodies larger than 64 KiB. Validation
errors return 400 with field-oriented text; oversized bodies return 413; storage
failures return 500 with an actionable message without exposing filesystem paths.
Local API reads/writes are serialized; this does not coordinate external file
editors or make config persistence power-loss atomic.

Both methods return the saved config in the original top-level shape, plus:

```json
{
  "host": "127.0.0.1",
  "port": 9090,
  "maxBodyBytes": 10485760,
  "logLevel": "info",
  "redactHeaders": null,
  "effective": {
    "host": "127.0.0.1",
    "port": 8080,
    "maxBodyBytes": 10485760,
    "logLevel": "info",
    "redactHeaders": null
  },
  "restartRequired": true
}
```

`effective` is the immutable startup configuration. The API never implies hot
reload: reverting saved settings to the effective values clears restartRequired;
starting a new process with the saved values also clears it. Empty and null
redaction lists compare equally. The UI edits only the saved top-level fields,
shows the effective configuration separately, and displays server error messages.
The restart warning is recovered on page load, not just shown after a save.

## Copy pending interceptions to Sender

The interception menu uses the additive GraphQL mutation
`createSenderRequestFromInterceptedRequest(id: ID!): SenderRequest!`. Stored-log
views retain `createSenderRequestFromHttpRequestLog`; neither mutation silently
falls back to the other's source. A missing/resolved pending ID returns an error.

Copying takes an independent pending snapshot and does not forward, drop or edit
it. Each copy creates a new Sender request in the project active when the Sender
operation starts, even if a different project opens during storage. Interception
queues are global, so this is an explicit copy into that destination project,
not a claim that the pending traffic originated in it. A storage failure never
retargets/retries in the newly active project. No active project is an error.

Copies retain URL escaping, repeated headers and complete request body bytes;
they attempt HTTP/2 like existing log copies. They omit the response and leave
`sourceRequestLogID` unset because interception can precede log persistence (or
logging may be bypassed). Existing 10 MiB inspection/replay limits still apply.
Snapshots are not log-redacted: this explicit copy includes original headers,
including credentials, like the pending editor. Treat saved Sender requests as
sensitive project data.

For response-phase items, request bytes are available only if a replay was
captured before sending or the request was genuinely bodyless. Enabling response
interception after sending may provide only metadata. Such an unavailable body
returns an error rather than saving a misleading empty-body request. The UI
surfaces copy errors and disables its copy action while the mutation is pending.

Regression checks:

```sh
go test -tags noembed ./pkg/api ./pkg/sender ./pkg/proxy/intercept
CGO_ENABLED=1 go test -race -tags noembed ./pkg/api ./pkg/sender ./pkg/proxy/intercept \
  -run 'TestGraphQLCopyPending|TestPendingClone|TestSentRequestReplayAvailability' \
  -count=5 -timeout=90s
cd admin && npm test && npm run typecheck && npm run lint && npm run export
```

These automate snapshot/API/persistence behavior, not interactive browser
acceptance of the menu, notification, navigation or retry workflows.

Local verification for this change passed with Go 1.26.10: full `noembed`
backend build/tests/race/vet, pinned Go lint (zero issues), and the focused race
checks above repeated five times. Admin tests (13), typecheck, lint and all ten
static-export pages also pass. No dependency versions were changed.

## Project transition cache consistency

Successful project open/close mutations now await Apollo `resetStore()`: it
clears the whole normalized cache (including inactive detail queries and list
pages) and refetches active observers. This deliberately replaces the incomplete
field-by-field invalidation and invalid `Project.type` fragments. Pending
interception queues remain global on the backend; refreshing their observers
must not be interpreted as moving traffic between projects.

The shared transition hook keeps loading active through refetch and exposes
mutation/refresh failures through the existing project UI errors. Failed or
partial-error mutations do not reset the cache. If the server changed projects
but the refresh fails, the UI explicitly advises reloading before continuing;
it does not claim that the transition was rolled back. This is client cache
consistency, not serialization of simultaneous project changes from multiple
components, browser tabs or API clients.

`cd admin && npm test` exercises the actual Apollo client/cache with a mock
transport. Four regressions cover populated A/B/A switches (including Sender
responses and interception settings), old detail/page eviction, closing,
unsuccessful mutation results, awaited refresh completion and refresh errors.
All 17 admin tests, typecheck, lint and the ten-page static export pass locally.
React rendering, interactive project controls and browser/network acceptance
remain unverified. No dependencies or backend behavior changed in this follow-up.
