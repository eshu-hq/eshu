# attestation

## Purpose

Two jobs for the agent review workflow:

- Bind a semantic review to the exact bytes it covered (a receipt), and verify
  that binding later.
- Decide, at `git push` time, whether a push has to carry that receipt.

`ci-gates review-attest capture|verify|pre-push` is the CLI over this package.
The package exposes the contract in `doc.go`.

## Ownership boundary

| Owns | Does not own |
|---|---|
| Receipt schema v1, capture, verify | Writing the review packet, claims or verdict |
| Default review paths under the worktree git dir | The `code-review` skill text (kit repository) |
| Agent versus human classification from process ancestry | The mechanical lanes and owner-order tokens (plug in through `LaneChecker` and `OwnerOrderChecker`) |
| Ref rules for agent pushes, the push log | pre-commit wiring (`scripts/dev/pre-push-review-attest.sh`) |

## Layout

| File | Contents |
|---|---|
| `receipt.go` | `Receipt`, read, write, `FirstChange`, `MismatchError`, `MissingReceiptError` |
| `collect.go`, `gitcmd.go` | Git collection with ambient `GIT_*` pointers removed |
| `paths.go`, `run.go` | `DefaultPaths`, `Options`, `Capture`, `Verify` |
| `process.go`, `classify.go` | `ProcessTable`, `Ancestry`, `Classify`, markers |
| `refs.go`, `prepush.go` | stdin parsing, ref rules, `PrePush` |
| `lanes.go` | Seams for receipt-less lanes and owner orders, with refusing defaults |
| `pushlog.go` | `push-log.jsonl` append and read |

## Decision flow

```mermaid
flowchart TD
    A[PrePush] --> B{Classify: agent executable in ancestry?}
    B -- ps fails --> X[refuse]
    B -- no --> H[print human push line, log, pass]
    B -- yes --> C{ref rules}
    C -- delete or tag --> P[pass]
    C -- main, unknown namespace, sha != HEAD, other branch --> X
    C -- branch update --> D{Verify with default paths}
    D -- match --> P
    D -- no --> E{LaneChecker}
    E -- passed --> P
    E -- no --> F{OwnerOrderChecker}
    F -- passed --> P
    F -- no --> X
```

Environment markers (`AgentEnvMarkers`) never decide the class. They are logged,
and a marker with no agent ancestor prints a warning and logs `human_with_marker`.
`ESHU_REVIEW_ATTEST_FORCE_AGENT=1` can only force the agent class; no value
yields a human class. It exists for the end-to-end hook test.

## Operator signals

One JSON line per decision per ref in `<git-common-dir>/eshu-review/push-log.jsonl`:
time, class, signal, markers, agent pid and start, branch, sha, remote name,
ref, lane, result, reason, and for lane passes the anchor head, counts and the
unenforced list. The remote URL is not logged because it can carry credentials.
Entries are written with one `O_APPEND` write, so on a local filesystem
concurrent pushes do not tear each other's lines. A failed log write prints a warning and does not change the
decision. An owner can audit every push logged as `human`, and a human push at a
time the owner did not push is the trace of the evasion the hook cannot stop.

## Known limits

- pre-commit hands a pre-push hook only the first ref that is not a delete and
  has commits the remote lacks. The Go decision checks every line it receives;
  under pre-commit that is one ref.
- An agent that pushes outside its own process tree (a detached terminal pane,
  `launchctl`, `at`) is classified human. CI stays the gate nobody can skip.
- The walk matches the `comm` basename. A harness that runs as `node` or `bun`
  does not match until its real executable name is verified.

## Change guidance

- Keep the receipt field order and the schema version: a new field is a v2 schema.
- Keep new git calls on `gitRepo` so `GIT_DIR` and friends stay stripped.
- A new agent executable or marker is one entry in `classify.go` plus a test case.
