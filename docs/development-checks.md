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
| noctx | Real HTTP requests use context. Only in-memory `httptest.NewRequest` diagnostics are excluded in test files. Existing connection-owned TLS handshake has a line-scoped exception pending tunnel-lifecycle work in #33; no cancellation behavior is silently changed here. |
| Stale suppressions | Remove unused gosec/unparam directives; retain unused-suppression analysis. |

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
