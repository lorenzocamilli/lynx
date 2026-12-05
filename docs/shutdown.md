# Shutdown and persistence lifecycle (#33)

## Normal termination

`run` returns errors instead of terminating the process. The CLI remains the
boundary that reports a command failure and chooses the exit status. Startup
validates configuration and binds the listener synchronously, so a bind failure
returns before token/CA/database creation. Other setup failures release acquired
listeners and database handles. Database file-lock acquisition waits at most
10 seconds rather than indefinitely.

On Interrupt, Unix SIGTERM, or parent-context cancellation:

1. Stop admitting application handlers and cancel their base contexts. The first
   termination signal restores normal signal behavior, so another interrupt can
   force termination.
2. Permanently close interception admission and abort both pending queues.
3. Stop HTTP admission, cancel proxy operations and close all tracked hijacked
   connections. This includes CONNECT before/during TLS negotiation, idle MITM
   tunnels, and HTTP 101 upgrades; upgrades are disconnected, not frame-drained.
4. Wait for proxy handlers and ordinary admin/proxy handlers to finish. SSE and
   Sender operations see cancellation. In-flight upstream requests may be
   canceled; shutdown does not undo actions already performed by a target.
5. Close response-log write admission and drain every previously accepted write.
   These writes have a service-owned context, so ordinary request cancellation
   does not prematurely discard completed response captures.
6. Close BoltDB only after all request producers and accepted writers exit.
   Return serving, persistence and close errors to the caller. The first async
   persistence failure is retained for shutdown reporting; each failure is also
   logged when it happens.

This is cancellation followed by ordered draining, **not** a promise that every
active request/stream will finish forwarding its full response. Resolve pending
interceptions and finish important replays before stopping the application.

## Deadline and force termination

The serving/handler/write/close phase shares one **10-second** shutdown budget.
At the deadline, close ordinary HTTP connections too and request cancellation of
response persistence. Bolt response writes check cancellation before starting
and after acquiring their transaction; an already-running commit or kernel I/O
cannot be forcibly interrupted by a Go context.

A deadline is **not proof that a handler or repository operation has exited**.
The runtime returns a deadline error but leaves its cleanup goroutine responsible
for waiting and closing the database afterward. It never closes BoltDB beneath
an active handler/writer just to claim a fast shutdown. Embedded callers must
allow that deferred cleanup to finish; the CLI's top-level failure exit can
terminate the process before it does. No durability/completion guarantee is made
for work interrupted by the deadline, a second signal, SIGKILL, or a power loss.
A blocked filesystem/connection-close syscall is not made cancelable by this
policy; the deadline bounds waiting in the runtime, not arbitrary OS operations.

Proxy and request-log services expose idempotent `Shutdown(ctx)` methods. A
context timeout requests cancellation but does not permit the caller to destroy
resources still used by those services. A later call can safely finish waiting.
Interception `Shutdown()` permanently aborts admission/queues; it is not a toggle
that can be reopened through settings.

## Verification

Regression coverage exercises:

- Bind failure without persistent-state side effects, invalid token setup,
  pre-canceled startup, unexpected listener/serve errors and setup lock release.
- Real Interrupt and SIGTERM in isolated Unix test subprocesses with temporary
  application directories (no operator token, CA or database is used).
- CONNECT during TLS negotiation and an established idle TLS tunnel; HTTP 101
  upgrade closure on both client and upstream sides; late proxy admission.
- Parent cancellation with SSE and pending interception, plus shutdown during
  blocked handlers and response persistence.
- Writes draining before database closure, explicit write cancellation and error
  reporting, deferred closure after a deadline, and concurrent write/admission
  shutdown races.

Run `make check` and `make lint-go`; focused repeated race checks use:

```sh
CGO_ENABLED=1 go test -race -tags noembed \
  ./cmd/lynx ./pkg/proxy ./pkg/reqlog ./pkg/proxy/intercept ./pkg/db/bolt \
  -run 'TestRun|TestShutdown|TestConcurrentWrite|TestOpenDatabase|TestCanceledResponse' \
  -count=3 -timeout=90s
```

Unix signal subprocess tests are build-tagged `unix`. Native Windows signal
behavior, Docker stop behavior and interactive browser workflows remain separate
platform/release checks (#38–40), not inferred from these tests or cross-builds.

### Verification checkpoint

Local verification used Go 1.26.10 and 1.27.3 on Linux amd64. Full backend
functional/race/vet checks and the pinned Go lint pass on both. `make check`
(including clean admin install/lint/typecheck/tests) and `make build` pass;
all ten UI pages export successfully. An older interception cancellation test
was found cloning the live request concurrently with its modifier: edits are now
prepared before handoff and the test joins the worker. Its request/response
modifier race checks pass 100 repetitions; no production race is inferred from
that test-only ownership error.

With Go 1.26.10 and `CGO_ENABLED=0`, real embedded builds also succeed for the
release matrix: Linux, Windows and macOS, each amd64 and arm64. The Linux amd64
binary was exercised with isolated temporary application data: embedded HTML/API
serving, complete proxied request/response bytes under a 4-byte capture cap,
truncation metadata, active SSE and pre-TLS CONNECT closure on SIGTERM, clean
exit, and token/capture persistence after restart and explicit project reopen.
This was an HTTP/runtime smoke test, **not** interactive browser acceptance.
Other native platforms, container runtime, packaging/SBOM/signing and release
approval remain separate gates.
