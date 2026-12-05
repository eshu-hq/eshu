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
| The receipt-less lanes and their proof from git (`Lanes`) | The numbers and path lists: `specs/review-lanes.v1.yaml` is the data source |
| Spending owner-order tokens and the terminal mint | GitHub state: open findings, PR claims, checks, the PR comment |

## Layout

| File | Contents |
|---|---|
| `receipt.go` | `Receipt`, read, write, `FirstChange`, `MismatchError`, `MissingReceiptError` |
| `collect.go`, `gitcmd.go` | Git collection with ambient `GIT_*` pointers removed |
| `paths.go`, `run.go` | `DefaultPaths`, `Options`, `Capture`, `Verify` |
| `process.go`, `classify.go` | `ProcessTable`, `Ancestry`, `Classify`, markers |
| `refs.go`, `prepush.go` | stdin parsing, ref rules, `PrePush` |
| `lanes.go` | `LaneChecker` and `OwnerOrderChecker` seams, with refusing defaults |
| `lanespec.go` | `LaneSpec`, `ParseLaneSpec`, `LoadLaneSpecAt` (reads the anchor's blob) |
| `lanecheck.go`, `lanedelta.go` | `Lanes`, the anchor, tier S measurement |
| `lanereplay.go`, `laneregions.go` | Rebase replay with `git merge-tree`, conflict regions, choice count |
| `ownerorder.go`, `ownerconsume.go`, `ownerpath.go`, `ownerread_*.go` | Token format, `OrderLine` grammar, `OwnerOrders`, symlink-free paths |
| `ownermint.go` | `MintTerminalOrder` |
| `pushlog.go` | `push-log.jsonl` append and read |

## Decision flow

```mermaid
flowchart TD
    A[PrePush] --> B{Classify: agent executable in ancestry?}
    B -- ps fails --> X[refuse]
    B -- no --> H[print human push line, log, pass]
    B -- yes --> C{ref rules}
    C -- delete of a branch other than main, or a tag --> P[pass]
    C -- main or master incl. delete, unknown namespace, sha != HEAD, other branch --> X
    C -- branch update --> D{Verify with default paths}
    D -- match --> P
    D -- no --> E{Lanes}
    E -- passed --> P
    E -- no --> F{OwnerOrders}
    F -- passed --> P
    F -- no --> X
```

Environment markers (`AgentEnvMarkers`) never decide the class. They are logged,
and a marker with no agent ancestor prints a warning and logs `human_with_marker`.
`ESHU_REVIEW_ATTEST_FORCE_AGENT=1` can only force the agent class; no value
yields a human class. It exists for the end-to-end hook test, and the terminal
mint refuses under it.

## Receipt-less lanes

Every lane measures from the anchor: the receipt in
`eshu-review/<branch>/receipt.json`. Its repository, worktree and branch must
match, and the claims, packet and verdict files must still match their hashes.
No anchor means no lane. Lanes never rewrite the receipt, so every limit is
cumulative since the last review; a new `capture` moves the anchor.

| Lane | Applies when | Proof |
|---|---|---|
| `tier-s` | the anchor is an ancestor of HEAD | `git diff --numstat` since the anchor stays within the spec's size caps, every file is in a listed class, none is an excluded or gate-named path, no test-class line was deleted, no added line matches a skip pattern |
| `rebase-identical` | history was rewritten and no commit conflicted | each anchor commit replays onto main with `git merge-tree --write-tree` to exactly the tree the branch holds |
| `row-4a` | rewritten, at least one conflict, within `conflict_lanes.row_4a` | conflicted files are in tier S classes and not excluded; resolutions stay inside the conflict regions |
| `conflict-fix` | rewritten, one conflicted file, within `conflict_lanes.conflict_fix` | any file type except an excluded path |

Commits added after a replayed rebase must also pass tier S on their own diff.
The choice count of a conflict region is the number of resolution lines that are
on neither side (in order) plus the number of main's lines the resolution drops.
Keeping both sides, or taking main's side, counts 0. Reworded or squashed
commits, a merge commit in either range, an edit outside a conflict region,
leftover markers and any non-conflicted file that differs from its replay all
fail the lane.

The lane spec is read with `git show <anchor>:specs/review-lanes.v1.yaml`. A
worktree edit never reaches the hook, a delta that touches the spec is never tier
S, and an anchor without the spec has no lanes until a review is captured on a
commit that carries it.

A pass logs `unenforced: open-findings,claims,checks,pr-comment`. The lanes do not
read GitHub, so those four criteria stay a reviewer obligation. They sit on top
of a lane that is already proven from git; a lane with no mechanical proof is
never accepted.

## Owner orders

A token under `<git-common-dir>/eshu-review/owner-orders/<id>.json` covers one
push for 60 minutes. The format is the eshu-agent-kit contract (`OwnerOrderToken`).

| Kind | Minted by | Spent by a push whose |
|---|---|---|
| `prompt` | the kit's prompt hook, from an owner line beginning `push it` | ancestry holds the bound harness pid with the same start time, and no other harness above it |
| `terminal` | `ci-gates review-attest owner-order --branch B --note "..."`, run by the owner | branch and worktree match the token |

Spending claims the token with one atomic rename into `owner-orders/used/`; of
concurrent pushes exactly one wins, and a push that later fails at the remote
still used its token. A symlink anywhere on the token path (`eshu-review`,
`owner-orders`, `used`, the file) is refused. A nested harness cannot spend a
prompt token: `claude -p "push it"` run from an agent's shell mints for the
child, so a harness above the bound one voids the order.

## Defense notes

| Choice | Why |
|---|---|
| `ps` runs by absolute path (`/bin/ps`, then `/usr/bin/ps`), failing closed | a `ps` shim on PATH could print a human ancestry and open both the agent class and the terminal mint |
| the lane spec is read from the anchor commit | lanes run after verify failed, which a dirty tree can cause; a worktree edit would widen the caps |
| an agent delete of `refs/heads/main` or `master` is refused | a delete carries no content, but removing the trunk is not a lane |

## Operator signals

One JSON line per decision per ref in `<git-common-dir>/eshu-review/push-log.jsonl`:
time, class, signal, markers, agent pid and start, branch, sha, remote name,
ref, lane, result, reason, and for lane decisions (passes and refusals) the
anchor head, counts and the unenforced list; a spent owner order also logs the
token id and kind. The remote URL is not logged because it can carry credentials.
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
