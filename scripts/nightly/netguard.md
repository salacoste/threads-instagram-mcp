# Netguard timeout probe

At `db5442a54797529b42d091e9b8bfb9a83cba0336` with `go1.27.5 darwin/arm64`,
a single bounded local execution of `scripts/nightly/netguard.sh` completed
all 100 repetitions of `TestNetguard_SizeAndTimeoutLimits/timeout` with zero
failures. A clean sample is inconclusive and does not explain the two nil
errors reported in run 52719773295, job 163162335994 at `b86d0eb`.

## Offline probe

Run from the repository root with a populated local Go module cache:

```sh
sh -n scripts/nightly/netguard.sh
sh scripts/nightly/netguard.sh
```

The script sets `LC_ALL=C GOPROXY=off GOTOOLCHAIN=local GOWORK=off`,
`GOFLAGS=''`, and `GONOPROXY=none`, and invokes:

```sh
go test -mod=readonly -json -race -count=100 -timeout=90s \
    -shuffle=1798624105272762258 \
    -run '^TestNetguard_SizeAndTimeoutLimits$/^timeout$' \
    ./internal/netguard
```

The shuffle seed records package order from CI. Filtering to a single
subtest cannot reproduce the full package scheduling conditions or load
present in Nightly.

### Outcome

| Metric | Value |
| --- | --- |
| Revision | `db5442a54797529b42d091e9b8bfb9a83cba0336` |
| Go version | `go1.27.5 darwin/arm64` |
| `starts` | `100` |
| `passes` | `100` |
| `skips` | `0` |
| `nil_error_failures` | `0` |
| `other_failures` | `0` |
| `completed` | `100` |
| `go_exit` | `0` |
| `classification` | `clean_inconclusive` |

The parser validates the JSON event stream for package
`github.com/salacoste/threads-instagram-mcp/internal/netguard`, requires an
outer package `start` and a single terminal package event (`pass` for
`clean_inconclusive`), and enforces 100 properly paired, complete
`TestNetguard_SizeAndTimeoutLimits` /
`TestNetguard_SizeAndTimeoutLimits/timeout` iterations. It rejects missing,
skipped, truncated, malformed, duplicate, out-of-order, trailing, or
wrong-package streams, preserves every non-zero `go test` exit status
(including empty, malformed, skipped, truncated, and interrupted runs), and
exits `1` only when `go test` returns `0` with an invalid stream. The parser
hardening was reviewed with synthetic `go test -json` event streams only; no
new Go probe execution was performed for this update.

## Control-flow trace

### Stall handler

In `internal/netguard/redirect_store_test.go:135-140`, `/stall` blocks on:

```go
select {
case <-r.Context().Done():
case <-releaseStall:
}
```

The handler writes no status line or body. `releaseStall` is closed only in
`t.Cleanup` after the subtests return. If `r.Context().Done()` resolves first
and the handler returns normally, `net/http` finishes the response with an
empty `200 OK` (`Content-Length: 0`) unless the connection is already closed.

### Context deadline and transport return

`NewClient` (`internal/netguard/netguard.go:392-411`) leaves
`http.Client.Timeout` unset and enforces the 80 ms deadline inside
`guardedRoundTripper.RoundTrip` (`internal/netguard/netguard.go:427-487`):

1. `req == nil || req.URL == nil` guard (`netguard.go:428-430`).
2. `ctx, cancel = context.WithTimeout(req.Context(), g.timeout)` and
   `req = req.Clone(ctx)` (`netguard.go:431-436`).
3. Pre-validation via `g.validator.CheckURL` (`netguard.go:443-446`):
   cancels the context and returns `(nil, err)` on failure.
4. `resp, err := g.base.RoundTrip(req)` (`netguard.go:448`).
5. Error branch (`netguard.go:449-469`): computes
   `timedOut := isTimeoutErr(req.Context(), err)` before calling
   `cancelIfNeeded()`. This is the PR #24 change (`4edadc6`). If `err` is a
   domain error with `Code != errs.CodeURLBlocked` and `timedOut` is true, or
   if `err` is a non-domain timeout error, it returns
   `errs.CodeMediaUnreachable{reason="timeout"}`. `errs.CodeURLBlocked` is
   preserved.
6. Success branch (`netguard.go:471-486`): checks
   `g.maxBytes > 0 && resp.ContentLength > g.maxBytes`. If exceeded, it
   closes `resp.Body`, calls `cancelIfNeeded()`, and returns
   `errs.CodeURLBlocked{reason="too_large"}`. Otherwise it wraps `resp.Body`
   in `boundedReadCloser` and returns `(resp, nil)` without checking
   `req.Context().Err()`.

### Response-body ownership

When `guardedRoundTripper.RoundTrip` returns `(resp, nil)`, `cancel` is not
invoked in `RoundTrip`; ownership transfers to `boundedReadCloser.Close()`
(`internal/netguard/netguard.go:530-536`), which closes the underlying
`resp.Body` and then calls `b.cancel()`. In the `timeout` subtest
(`redirect_store_test.go:191-199`), `resp.Body` is closed immediately
without calling `Read`, so a body timeout inside `boundedReadCloser.Read`
cannot fire there.

## Interpretation

### Excluded by a nil error

A `got err=<nil>` failure at `internal/netguard/redirect_store_test.go:198`
excludes:

- the nil-request / nil-URL guard (`netguard.go:428-430`),
- the pre-validation error return (`netguard.go:443-446`),
- the entire `if err != nil` branch (`netguard.go:449-469`), including
  PR #24's `isTimeoutErr` classification before `cancelIfNeeded()`,
- the `Content-Length > g.maxBytes` rejection (`netguard.go:471-479`), and
- any `CheckRedirect` failure (`/stall` does not redirect).

The nil result must have exited through `return resp, nil` at
`netguard.go:486`.

### Still unobserved

- Whether `req.Context().Err()` was already `context.DeadlineExceeded` when
  `g.base.RoundTrip(req)` returned `(resp, nil)`.
- Whether `r.Context().Done()` fired on the server side (and when relative
  to the 80 ms client deadline) before `releaseStall` closed.
- The returned `StatusCode` and `ContentLength` on a failing nil-error
  iteration (for example, an empty `200 OK` flushed as the handler returned).
- Whether full-suite scheduling contention or HTTP/2 framing affects the
  timing between deadline expiry and header completion.

## Smallest next check

In a separate approved change, instrument only the failing nil-error path in
a temporary diagnostic (or local reproduction) to record:

1. elapsed time from request start relative to the 80 ms timeout,
2. `resp.StatusCode` and `resp.ContentLength` (closing `resp.Body` after
   inspection),
3. `req.Context().Err()` at the moment `g.base.RoundTrip(req)` returns
   `(resp, nil)`, and
4. whether `r.Context().Done()` fired inside the `/stall` handler.

If `req.Context().Err()` is `context.DeadlineExceeded` when `RoundTrip`
returns `err == nil`, any future production fix in
`guardedRoundTripper.RoundTrip` must:

- preserve `errs.CodeURLBlocked` precedence (including URL validation and
  `Content-Length > g.maxBytes`),
- close the discarded `resp.Body` before returning,
- cancel the request context before returning, and
- keep `boundedReadCloser` and `maxBytes` enforcement unchanged on
  non-timed-out responses.

No production code, tests, timeouts, or dependencies were changed in this
story.
