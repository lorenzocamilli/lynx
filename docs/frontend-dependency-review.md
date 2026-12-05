# Frontend dependency review — issue #25

## Scope and decision

This is a point-in-time **online** npm audit and compatibility check on
2026-11-04, not a browser security audit. The four original production-dependency
findings are remediated in this change and the production audit gate passes. **This is
not release approval:** the full development dependency graph still needs
remediation/review, and hosted CI/browser acceptance has not been verified for
this change. Keep #25 open until the residual-risk decision is reviewed.

## Compatible changes

No `--force`, blanket overrides, framework-major upgrade or React upgrade was
used. Next.js and its ESLint config move together within the existing major.
Transitive patches were selected through the parents' existing ranges.

| Package | Previous lock | Updated lock | Reason |
| --- | --- | --- | --- |
| next / eslint-config-next | 16.3.2 | 16.4.5 | Next server/image/cache/development advisories; align the lint integration. |
| sharp | 0.35.3 | 0.35.5 | Native image-library advisories. |
| source-map-js | 1.2.1 | 1.2.2 | Source-map processing denial of service. |
| baseline-browser-mapping | 2.10.43 | 2.11.35 | Process termination on invalid input. |
| shell-quote (development) | 1.10.0 | 1.12.0 | Command-injection advisory in GraphQL Codegen's toolchain. |
| @fastify/busboy (development) | 3.2.0 | 3.2.4 | Multipart parsing denial of service/header injection. |
| browserslist (development) | 4.28.6 | 4.29.5 | Memory growth and custom-stats handling. |
| fast-uri (development) | 3.1.6 | 3.1.9 | URI parsing/serialization confusion. |
| js-yaml (development) | 4.3.1 | 4.3.2 | Merge-processing CPU exhaustion. |
| brace-expansion (development) | 1.1.18 / 5.0.9 | 1.1.21 / 5.0.12 | Unbounded expansion/recursion. |

Matching optional SWC/sharp platform packages and browser-target data also
update in the lockfile. They have not been runtime-tested on other platforms.
Only next/eslint-config-next minimums change in package.json; patch updates do
not add production dependencies.

## Exposure assessment

- **Embedded Go/static-export runtime:** ships exported HTML/JS/CSS, including
  Next's browser assets, but no Node/Next server, Image Optimization API, Server
  Actions/cache server or native sharp process. The reported Next server/native
  image findings are not evidence of RCE in the embedded Go binary. This does
  not prove every frontend dependency path harmless.
- **Build/development/optional `next start`:** Next and transitive tooling execute
  on the developer or CI machine. A static release does not excuse leaving that
  software vulnerable. Do not expose a development server to untrusted networks,
  and do not build/generate from untrusted schemas, documents or configuration.
  `next start` is not the shipped runtime and has not been acceptance-tested.
- **Source maps/browser targets:** source-map-js and baseline-browser-mapping are
  transitive PostCSS/target-selection tooling. They are patched rather than
  waived based only on runtime assumptions.
- **GraphQL Codegen/lint residuals:** the configured generator reads the local
  `pkg/api/schema.graphql` and checked-in operations; it is not a network GraphQL
  service. Nevertheless, malformed/untrusted input can cross its trust boundary
  during development and CI. Audit reachability is not a demonstrated exploit.

## Remaining full-audit findings

The final full audit reports **42 affected packages: 34 high, 8 moderate, no
critical**. npm counts vulnerable ancestors as well as advisory-bearing packages;
these are not 42 distinct vulnerabilities or demonstrated exploitable paths.
The production-only audit reports zero, so these remaining findings are in the
development graph.

Advisory-bearing remaining families include:

- `@graphql-tools/utils` prototype pollution, including older copies pinned by
  GraphQL Codegen plugins;
- `@graphql-tools/executor-legacy-ws` TLS validation and cross-request/subscription
  isolation findings;
- `zod` constrained-collection memory exhaustion;
- `minimatch` glob-part amplification, propagated through TypeScript ESLint and
  GraphQL configuration tooling.

npm proposes major Codegen/plugin changes or even downgrades for some ancestor
packages. Those are **not** accepted automatically: evaluate compatible parent
upgrades, then regenerate and compare the TypeScript GraphQL API and test core
UI workflows. Do not force a transitive major over incompatible parent ranges
merely to get a zero count. Further compatible upgrades may also be available;
this pass does not claim every possible remediation is exhausted.

A broad non-force development `npm audit fix --package-lock-only` attempt timed
out during dependency resolution; it is not counted as completed remediation.
The targeted updates above completed, and a clean install verified the resulting
lockfile. Residuals are disclosed, not silently waived. Before release, either
remediate them with compatibility evidence or obtain an explicit, scoped
maintainer risk decision. The existing production CI gate has not been weakened.

## Reproduction and checks

From `admin/`, on Node.js **22.23.4**:

```bash
npm ci --legacy-peer-deps
npm run lint
npm run typecheck
npm audit --omit=dev --audit-level=high  # online; passes, zero findings
npm audit --json                       # online; reports the residuals above
npm run export
```

A clean npm ci, ESLint, TypeScript check and all ten static-export pages pass.
The root `make build` also embeds the export and builds the Go binary successfully;
`./lynx --version` runs without starting services.
Next.js warns that React 18 support is deprecated for the next framework major;
React 18 still builds here. Do not bundle a React-major migration into advisory
patching without separate UI verification. Interactive browser workflows and
non-Linux/native platform builds remain unverified.

## Resource-policy verification follow-up (#32)

The clean installation during #32 verification now reports **44** development
findings (1 critical, 35 high, 8 moderate), rather than the earlier 42. A fresh
online `npm audit --omit=dev --audit-level=high` still reports **zero** production
findings. The full `npm audit --json` completed this time and confirmed those
counts. No dependencies or lockfile were changed in #32, and no residual finding
was accepted or waived. #25 remains open for compatible tooling remediation or
an explicit scoped maintainer decision. Advisory databases change over time;
retain the earlier analysis as historical evidence, not the current audit count.
