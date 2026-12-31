# attestation

## Purpose

Two jobs for the agent review workflow:

- Bind a semantic review to the exact bytes it covered (a receipt), and verify
  that binding later.
- Decide, at `git push` time, whether a push has to carry that receipt.

`ci-gates review-attest capture|verify|pre-push|owner-order` is the CLI over this package.
The package exposes the contract in `doc.go`.

## Ownership boundary

| Owns | Does not own |
|---|---|
| Receipt schema v1, capture, verify | Writing the review packet, claims or verdict |
| Default review paths under the worktree git dir | The `code-review` skill text (kit repository) |
| Agent versus human classification from process ancestry | The kit's prompt hook that mints `kind=prompt` tokens (eshu-agent-kit) |
| Ref rules for agent pushes, the push log | pre-commit wiring (`scripts/dev/pre-push-review-attest.sh`) |
| The `LaneChecker` and `OwnerOrderChecker` seams and the order they run in | The lane proofs (`lanes/`) and the owner-order tokens (`orders/`) |
| Printing every reason when a push is refused | The numbers and path lists: `specs/review-lanes.v1.yaml` is the data source |

## Layout

| Path | Contents |
|---|---|
| `receipt.go` | `Receipt`, read, write, `FirstChange`, `MismatchError`, `MissingReceiptError` |
| `collect.go`, `gitcmd.go` | Git collection through `GitRepo`, with ambient `GIT_*` pointers removed |
| `paths.go`, `run.go` | `DefaultPaths`, `Options`, `Capture`, `Verify` |
| `process.go`, `classify.go` | `ProcessTable`, `Ancestry`, `Classify`, markers |
| `refs.go`, `prepush.go` | stdin parsing, ref rules, `PrePush` |
| `checkers.go` | `LaneChecker` and `OwnerOrderChecker` seams, with refusing defaults |
| `pushlog.go` | `push-log.jsonl` append and read |
| `lanes/` | The receipt-less lanes: spec, anchor, tier S, rebase replay (see its README) |
| `orders/` | Owner-order tokens: grammar, consume, terminal mint (see its README) |
| `testrepo/` | Scratch git repositories for the tests of `lanes/` and `orders/` |

`lanes/` and `orders/` import this package. `go/tools/internal/devcmd/ci-gates` wires them into
`PrePushDeps`, so this package never imports them.

## Decision flow

```mermaid
flowchart TD
    A[PrePush] --> B{Classify: agent executable in ancestry?}
    B -- ps fails --> X[refuse]
    B -- no --> H[print human push line, log, pass]
    B -- yes --> C{ref rules}
    C -- delete of a branch other than main --> P[pass]
    C -- any tag, main or master incl. delete, unknown namespace, sha != HEAD, other branch --> X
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
yields a human class. It exists for the end-to-end hook test, and the terminal
mint refuses under it.

## Receipt-less lanes and owner orders

A push that does not verify against a receipt can still go through one of two
doors, both described in their own packages: a receipt-less lane proven from git
objects (`lanes/README.md`) or one spent owner order (`orders/README.md`). Under
`specs/review-lanes.v1.yaml`, all files under `scripts/tests/` (self-tests,
`suites/`, and relocated JSON/YAML/text fixtures) are classified as append-only
`test_class` on Tier S, while gate-named paths stay in `excluded_paths` via
`gate_roots`. When
both fail the hook refuses and prints each lane's first failing criterion, the
`push it` phrase and the terminal command that mints an order.

## Defense notes

| Choice | Why |
|---|---|
| `ps` runs by absolute path (`/bin/ps`, then `/usr/bin/ps`), failing closed | a `ps` shim on PATH could print a human ancestry and open both the agent class and the terminal mint |
| the lane spec is read from the anchor commit | lanes run after verify failed, which a dirty tree can cause; a worktree edit would widen the caps |
| an agent delete of `refs/heads/main` or `master` is refused | a delete carries no content, but removing the trunk is not a lane. The refusal holds for a native git hook; pre-commit skips deletes and runs no hook when every ref is a delete, so under pre-commit the GitHub ruleset on main is the guard |
| an agent tags only merged commits | a `v*` tag starts the publish workflows and an `sdk/go` tag is permanent in the Go module proxy, so an agent may create a tag only when its commit (an annotated tag is peeled) is already on `refs/remotes/origin/main`, which went through review and CI; that passes as lane `merged-tag`. A tag on any other commit, a tag move and a tag delete are refused; a human tag push passes. The tag case sits above the delete case so a tag delete is refused too |
| owner orders are spent only after every ref's rules passed | an order covers one whole push, so a refused sibling ref must not use it up |
| the adapter picks its mode by argument count, never by environment | a process that sets `PRE_COMMIT_*` cannot swap the refs git is pushing for one it chose |

## When the hook binary cannot be built

`scripts/dev/pre-push-review-attest.sh` builds `ci-gates` in two stages. Stage 1
is offline (`GOPROXY=off`, fixed in the script), so a cold cache fails at once.
If it builds, this package decides. If not, `scripts/lib/common/review-attest-fallback.sh`
classifies the push: no agent ancestor passes as a human push, with the stage 1
cause logged and no network call; an agent ancestor goes to stage 2, a normal
networked build with no timer, after which this package decides, or the push is
refused with the build error; an unreadable process table is refused and logged.
The shell walk and `classify.go` read the
same list (`agent-executables.txt`, embedded here) and are checked against one
fixture table (`testdata/ancestry-fixtures.tsv`) by a Go test and by
`scripts/tests/test-review-attest-fallback.sh`. Its log lines carry only `LogEntry`
fields, with `signal` set to `shell-fallback:no-agent-ancestor`,
`shell-fallback:ancestor:<name>`, `shell-fallback:forced-agent` or
`shell-fallback:process-table-error`.

## Operator signals

One JSON line per decision per ref in `<git-common-dir>/eshu-review/push-log.jsonl`:
time, class, signal, markers, agent pid and start, branch, sha, remote name,
ref, lane, result, reason, and for lane decisions (passes and refusals) the
anchor head, counts and the unenforced list; a spent owner order also logs the
token id and kind. The remote URL is not logged because it can carry credentials.
Entries are written with one `O_APPEND` write, so on a local filesystem
concurrent pushes do not tear each other's lines. A failed log write prints a warning and does not change the
decision. An owner can audit every `class=human` push and every
`lane=owner-order` pass (with `token_id`, `token_kind`, and `reason`) against
actual owner authorizations; a `human` push or `owner-order` spend at a time
the owner did not authorize one is the trace of local evasion the hook cannot
stop, and CI remains the non-bypassable gate.

## Known limits

- NOT_COVERED: under pre-commit, the tag rule runs only when pre-commit calls
  the hook. It does not for a tag on a commit the remote already has or for any
  tag delete, so an agent can push a tag on an unmerged commit the remote
  already holds (a pushed feature branch), or delete a tag, there. A release
  tag on a main commit is in the same set and would pass anyway. The native
  hook sees every tag ref. A v* tag that reaches GitHub still cannot publish
  without a person: the Publish Image workflow gates every v* tag publish job
  on the `release-publish` GitHub Environment approval
- pre-commit hands a pre-push hook only the first ref that is not a delete and
  has commits the remote lacks. The Go decision checks every line it receives;
  under pre-commit that is one ref.
- An agent that pushes outside its own process tree (a detached terminal pane,
  `launchctl`, `at`) is classified human. CI stays the gate nobody can skip.
- The replay base is the local `refs/remotes/origin/main`, which an agent can
  move with `git update-ref`. That is the same trust level as a self-captured
  receipt, so this is recorded as NOT_COVERED rather than fixed; CI stays the gate.
- NOT_COVERED (same-UID local trust boundary for owner-order tokens):
  `orders.MintTerminal` refuses agent callers on the CLI path and tokens are
  one-spend via atomic rename, but token files are plain JSON in
  `<git-common-dir>/eshu-review/owner-orders/` (writable by the same local UID
  as the agent). A process with git-dir write access can create a token file
  directly without calling `MintTerminal` or the kit prompt hook — the same
  local trust boundary as a self-captured receipt or `git update-ref`.
  `push-log.jsonl` logs every `lane=owner-order` pass (with `token_id`,
  `token_kind`, and `reason`) alongside every `class=human` push for owner
  audit, and CI remains the non-bypassable gate.
- The walk matches the `comm` basename. A harness that runs as `node` or `bun`
  does not match until its real executable name is verified.

## Change guidance

- Keep the receipt field order and the schema version: a new field is a v2 schema.
- Keep new git calls on `GitRepo` so `GIT_DIR` and friends stay stripped.
- A new agent executable is one line in `agent-executables.txt` plus a row in
  `testdata/ancestry-fixtures.tsv`; a new marker is one entry in `classify.go`
  plus a test case.
