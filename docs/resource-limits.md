# First-release resource policies (#32)

These policies separate faithful proxy forwarding from finite inspection and
stored captures. They are per-body/per-query/per-queue limits, **not** a global
process-memory, disk-quota, concurrency or slow-client timeout guarantee.

| Boundary | Policy |
| --- | --- |
| Proxy capture | `maxBodyBytes` in saved/startup config; default 10 MiB per body. Only this prefix is stored. |
| Proxy forwarding without interception | Not size-capped by logging. Replay the prefix **and lookahead byte** before the unread stream; closing the replacement closes the original stream. |
| Editable interception and body filters | 10 MiB per body. Read at most limit + 1; oversized bodies fail closed, never publish or forward a partial editable snapshot. Disable interception to proxy larger streams without this inspection cap. |
| Pending interception | At most 32 entries and 64 MiB of captured body payload across both queues. Response entries count their associated request body too. Excess admission fails closed; resolve pending items before retrying. |
| Sender input/replay | 10 MiB per request body, including persisted/legacy Sender requests. A request log explicitly marked truncated cannot be cloned. |
| Sender response capture | Store at most 10 MiB of decompressed content plus a truncation flag; close the upstream response rather than draining an unlimited remainder. Gzip output, not just compressed input, is bounded. |
| Log/Sender repository lists | Default 50 records, maximum 100; zero/omitted means default, never unlimited. Negative offsets/limits and limits above 100 are errors. Retain at most 32 MiB of encoded records in a page; a page can therefore be shorter than requested. An individual encoded record over 32 MiB causes a list error; retrieve it by ID. |
| GraphQL input | At most 24 MiB for JSON/multipart HTTP input and complexity 300 per operation (traffic list/detail roots cost 100 plus their selection, allowing at most two such roots rather than arbitrarily multiplying their budgets with aliases). This can reject escaped/large JSON even when its decoded body alone fits 10 MiB. |

## Truncation and replay

`HttpRequestLog.bodyTruncated` and `HttpResponseLog.bodyTruncated` are additive
GraphQL Boolean fields backed by persisted Gob fields. An exact-fit body is not
truncated: capture probes one additional byte, preserves it for forwarding, and
sets the flag only if bytes actually exist beyond the stored prefix.

Log detail and Sender response views show a warning for truncated captures.
Copy-to-Sender rejects explicitly truncated request logs at the service boundary;
the UI displays that error. Copy-as-cURL also refuses a truncated request instead
of exporting an apparently complete replay. Response `size`/`Size` describes the
stored decompressed prefix, not the total upstream transfer.

Records written before truncation metadata existed decode with the Go zero
value (`false`). **Completeness of historical captures cannot be inferred from
that value.** No migration can recover discarded bytes: recapture old traffic
before replay if completeness is uncertain. Redaction remains independent and
can also make a capture unsuitable for an exact replay.

## Paging and cancellation

Log and Sender history use bounded 50-record pages with Newer/Older navigation,
not an ever-growing limit. Advance by the actual number of returned records so
a byte-shortened page does not skip entries; remember visited offsets for the
return path. A full nonempty last page may lead to one empty page before the UI
can determine there are no older records. Offset pagination is not a snapshot:
concurrent inserts/deletes can shift pages. Broader project/cache invalidation
remains #28, not claimed fixed by pagination.

Repository scans check context cancellation between records. GraphQL Sender
mutations retain the caller context, so cancellation can stop HTTP response
buffering. Cancellation does not undo a request already received by the target.
Inspection rejects an already-canceled request before reading. Network streams
remain subject to net/http cancellation behavior; arbitrary custom `io.Reader`
implementations cannot be forcibly interrupted by a byte limit. Slow/stalled
streams and shutdown use the separate [lifecycle contract](shutdown.md) (#33).

Queue payload accounting does not include Go object/header overhead, bodies
being prepared concurrently before admission, or caller-owned clones. The list
budget measures encoded database bytes, not exact heap usage. Explicitly raising
`maxBodyBytes` increases capture allocation and single-record detail costs; it
does not raise inspection/replay limits. No global memory ceiling is promised.

## Verification

Backend regressions cover exact/over-limit captures and original stream closing,
large and gzip-expanded Sender responses, fail-closed inspection, canceled
inspection and in-flight Sender response reads, queue admission, persistence of
truncation flags, bounded default/invalid/byte-shortened list pages, GraphQL
input/complexity limits and truncation conversion. Existing HTTP upgrade and
legacy-database compatibility regressions remain enabled.

Regenerate schema outputs with `go run github.com/99designs/gqlgen generate`
and `cd admin && npm run generate`. Run `make check`, `make lint-go`, and
`make build` before publication. Interactive browser acceptance is separate (#38).
