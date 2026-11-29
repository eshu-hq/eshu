# testutil/logging — agent instructions

## Read first

- `doc.go` — what lives here.
- `capture.go` — `Buffer`, `CaptureStandardLogger`, `CaptureSlogDefault`.
- `sink_swap_detector_test.go` — the AST detector behind the repo guard.

## Invariants

1. Every helper lives in an ordinary `.go` file and is exported, so other
   packages' tests can import it. Test-only: no production file may import
   this package.
2. A capture keeps its `t.Setenv` guard. Removing it lets a parallel test take
   the process-global sink again, the race this package exists to prevent
   (#11754).
3. Cleanup restores every piece of global logger state a capture changed:
   the standard logger writer, its flags when slog touched them, and the slog
   default.
4. Tests outside this package never repoint a process-global logger:
   `log.SetOutput`, `log.SetFlags`, `log.SetPrefix`, `slog.SetDefault`, a
   function value of any of those, or `.SetOutput`/`.SetFlags`/`.SetPrefix`
   chained off `log.Default()` or `slog.Default()`, under any import alias or
   dot import. `TestNoRawGlobalLogSinkSwapsInTests` enforces it and
   `TestFindGlobalSinkSwapsSpellings` pins each spelling. Add an
   `allowedSinkSwaps` entry only for a function that cannot take a
   `*testing.T` capture (a benchmark discarding output) or cannot import this
   package (the nested `coreserve` module), with its reason. Extend the
   detector's table before adding a spelling to the guard.

## When a capture panics

The panic means the capturing test, or one of its parents, calls
`t.Parallel`. Remove `t.Parallel` from that test and its parents, or give the
code under test an injected logger and assert on that instead. Never wrap the
call in `recover` outside this package's own guard test.
