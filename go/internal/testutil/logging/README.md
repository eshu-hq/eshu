# testutil/logging

## Purpose

Race-free capture of the process-global loggers in tests. Created for #11754,
where a parallel test pointed the standard logger at a plain `bytes.Buffer`
while a sibling parallel test logged through it, and `go test -race` failed the
whole `storage/postgres` package. See `doc.go` for the godoc contract.

## Ownership boundary

Test helpers only, no production behavior. No production file may import this
package.

## Exported surface

- `Buffer` — a mutex-guarded `io.Writer`; `String()` and `Bytes()` return a
  snapshot taken under the lock (`Bytes()` is a copy the caller owns).
- `CaptureStandardLogger(t)` — points `log.Printf` and friends at a new
  `Buffer` and restores the previous writer in `t.Cleanup`.
- `CaptureSlogDefault(t, newHandler)` — installs `slog.New(newHandler(buf))`
  as the slog default and restores the slog default, the standard logger
  writer, and the standard logger flags in `t.Cleanup`.

## Gotchas / invariants

- Both captures call `t.Setenv`, so they panic in a test that called
  `t.Parallel` (or has a parallel ancestor), and a later `t.Parallel` panics.
  That is deliberate: Go runs sequential top-level tests to completion before
  any parallel test resumes, so only a sequential test owns the global sink.
  Do not work around the panic; drop `t.Parallel` from the capturing test and
  its parents, or inject a logger instead of capturing the global one.
- `slog.SetDefault` with a custom handler also redirects the standard logger
  and zeroes its flags. Restoring only the slog default leaves `log.Printf`
  writing into the old handler, which is why `CaptureSlogDefault` restores all
  three.
- Assert with `strings.Contains` or by filtering on your own marker. A capture
  holds every line the code under test logs, not only the one you look for.

## Repo guard

`sink_swap_guard_test.go` walks every `_test.go` file under `go/` and fails on
any of these spellings outside this package (#11774); `sink_swap_detector_test.go`
holds the AST detector and `TestFindGlobalSinkSwapsSpellings` pins each one:

- a call to `log.SetOutput`, `log.SetFlags`, `log.SetPrefix`, or
  `slog.SetDefault`, through any import alias or a dot import;
- a function value of one of those (`f := log.SetOutput`, a package-level
  `var`, an argument, a field assignment);
- `.SetOutput`, `.SetFlags`, or `.SetPrefix` chained off `log.Default()` or
  `slog.Default()`, as a call or a method value.

It does not follow a logger held in a variable (`l := log.Default();
l.SetOutput(w)`). `slog.SetLogLoggerLevel` and plain reads of
`slog.Default()` or `log.Default()` are not flagged.

The only exemptions are the entries in `allowedSinkSwaps`, keyed `path#Func`,
each with a reason: benchmarks that silence the sink with `io.Discard`, and
one test in the nested `go/coreserve` module, which pins a published `go/`
release that predates this package. A stale entry fails the guard too.

## Telemetry

None. Test helpers emit no signals.

## Related docs

- `go/internal/storage/postgres/AGENTS.md`
