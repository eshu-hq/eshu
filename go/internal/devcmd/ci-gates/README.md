# ci-gates

The `ci-gates` command is the CLI front end for the CI gate registry
([#4213](https://github.com/eshu-hq/eshu/issues/4213)). It gives any local
workflow a single command to find out which local verifiers apply and which
blocking GitHub checks a pull request must pass.

The backing registry is `specs/ci-gates.v1.yaml`. The typed loader, selector,
validator, and glob matcher live in [`internal/cigates`](../../cigates).

## Subcommands

### parser-relationship-kit

Runs `parserkit.Run` (`internal/devcmd/ci-gates/parserkit`) for parser, relationship, maturity, ledger, and Rust test-command lockstep: `ci-gates parser-relationship-kit [--repo-root <path>] [--base <ref>]`.

### select

```bash
ci-gates select \
  --registry specs/ci-gates.v1.yaml \
  --tier pre-pr \
  [--base origin/main] \
  [--paths-from paths.txt | --paths-from -] \
  [--explain] [--json]
```

Prints one selected gate id per line (registry order). Changed paths default to
`git diff --name-only <base>...HEAD` + staged + unstaged, mirroring
`scripts/dev/pre-pr.sh`.

- `--explain`: annotate each line with why the gate was selected, skipped, or
  CI-only.
- `--json`: emit a structured object `{tier, base, selected, skipped, ci_only}`.
- `--paths-from <file>`: read changed paths from a file (one per line). Pass
  `-` for stdin. Use this for hermetic tests that bypass git.
- `--category <list>`: comma-separated category filter (e.g.
  `exactness,telemetry`). Gates outside the set are reported as skipped, not
  dropped. Empty means all categories.

### run

```bash
ci-gates run \
  --registry specs/ci-gates.v1.yaml \
  --tier pre-pr \
  [--base origin/main] \
  [--paths-from paths.txt] \
  [--category exactness,telemetry,hygiene,docs] \
  [--self-tests all|changed] [--blocking-only] \
  [--pre-pr-whole-module] \
  [--report-file /path/to/report.json] \
  [--repo-root /path/to/repo]
```

`--category` filters the run to the listed categories. `make pre-pr` uses
`--category exactness,telemetry,hygiene,docs` for credential-free contract,
policy, and documentation gates (#4214), leaving the race lane to #4215 and
the heavy pre-push gates (gosec, console e2e, frontend) out of this step.

Runs each selected gate's `local.command` and then its non-empty
`local.test_command` via `/bin/sh -c`. Byte-identical command/test-command
pairs run once. Separate selected rows also reuse a byte-identical command when
both rows declare the same `ci.workflow` and `ci.job`; the runner prints
`REUSE`, attributes the shared result to each gate, and still applies each
gate's own blocking or advisory disposition. Commands with different hosted
owners remain independent. The runner accumulates all results (including
running a test command after its gate command fails) and exits non-zero if any
blocking gate failed. CI-only gates are printed as `CI-ONLY` and never
executed.

`--self-tests changed` uses a gate's optional `self_test_triggers` to keep
tests of the verifier itself out of a product-only change. A gate without that
field keeps the safe legacy behavior and always runs its distinct
`test_command`. `--blocking-only` leaves advisory gates outside the promotion
path. `--report-file` writes an atomic mode-0600 JSON record with command
hashes, durations, reuse, skip reasons, and failure counts. `make pre-pr` uses
these policy and reporting flags; `make pre-pr-full` includes advisory gates.

`--pre-pr-whole-module` is the full pre-PR lane's registry-owned scheduling
mode. It requires the blocking `go-fmt`, `go-lint`, `go-build`, and `go-vet`
registry rows, runs formatting before lint while build and vet run in parallel,
and seeds normal dispatch with those exact command results. Matching selected
rows report reuse and retain the original failure; missing or malformed core
rows fail before any command runs. The resolved core order must begin with
`go-fmt`, then `go-lint`; an unsafe order also fails before dispatch. The
documentation-only fast lane omits this mode and retains its explicit skip report.

For a `command` shape of `bash scripts/verify-*.sh`, the inner `bash` token
resolves via PATH, and on macOS that finds the system `/bin/bash` (3.2.57)
ahead of any Homebrew install. Bash 3.2 lacks bash 4.0+ features
(`declare -A`) that some `verify-*.sh` gates use, which used to false-fail a
blocking gate like `docs-catalog-metadata` on a developer's Mac even though
the script passes under bash >= 4.4 and CI's Linux `bash` is already >= 4.x
([#5050](https://github.com/eshu-hq/eshu/issues/5050)). `run` now resolves a
qualifying bash (PATH, then `/opt/homebrew/bin/bash`, then
`/usr/local/bin/bash`) and prepends its directory to the subprocess PATH, so
the common case passes outright; each such script also carries its own
bash >= 4.4 precondition guard as defense-in-depth.

`run` also strips `GOROOT` from every gate subprocess's environment.
`scripts/dev/run-selected-gates.sh` launches this binary via `go -C go run`,
and when `go/go.mod` requests a newer Go than the host toolchain, the
`GOTOOLCHAIN=auto` switch exports the downloaded toolchain's `GOROOT` to the
runner process. Handed on to gates, that `GOROOT` makes any gate running `go`
in a module the host toolchain already satisfies (`sdk/go/collector`,
`examples/collector-extensions/scorecard`) pair the host `go` driver with the
switched toolchain's tools — every package then fails with
`compile: version "go1.X" does not match go tool version "go1.Y"`. With
`GOROOT` cleared, each gate's `go` command derives its root from its own
binary and re-switches per its own `go.mod`, so both module families stay
self-consistent. This is the runner-wide form of the per-`go install`
isolation `scripts/dev/precommit-go.sh` got in
[#6113](https://github.com/eshu-hq/eshu/pull/6113).

### audit-scripts

```bash
ci-gates audit-scripts \
  --registry specs/ci-gates.v1.yaml \
  --repo-root . \
  [--unreferenced-only] [--json]
```

Inventories every regular Git-tracked `.sh` file present in the work tree and
reports typed evidence from gate commands and triggers, workflow run blocks,
literal shell-source edges, and other exact repo-relative path mentions. Gate
triggers show selection coverage; they do not count as usage. Results are
deterministic and credential-free. `--unreferenced-only` narrows the rows while
retaining totals for the full inventory.

`unreferenced` is an investigation signal, not a deletion verdict. It means no
supported in-repository usage reference was observed; maintainers, community
users, or external automation may still invoke the script directly.

### review-attest

```bash
ci-gates review-attest capture   # then verify; no flags needed
ci-gates review-attest pre-push [--repo-root R] <remote-name> <remote-url>
ci-gates review-attest owner-order --branch B --note "push it" [--repo-root R]
```

`capture` records the exact review inputs on a clean named feature branch;
`verify` recomputes them (base, head, diffs, commit range, worktree,
submodules, claims, packet, verdict). A mismatch names the first changed field
and voids the receipt. Omitted flags resolve to
`<git-dir>/eshu-review/<branch>/`, and an omitted `--base` stores the
merge-base sha of `origin/main`. `pre-push` is the hook entry: it refuses an
agent push with no matching receipt, proven lane or owner order (rules in
`internal/review/attestation`, with the lane and owner-order checkers from its
`lanes` and `orders` subpackages wired in `review_attest.go`; lane data in `specs/review-lanes.v1.yaml`).
`owner-order` is the owner's terminal mint for one push; it refuses an agent
ancestor.

### reuse

```bash
ci-gates reuse \
  --registry specs/ci-gates.v1.yaml \
  --repo eshu-hq/eshu \
  --pr 1234 \
  --head-sha <exact pr head sha>
```

Prints `reuse`, `source_sha`, `source_full_sha`, HEAD `tree`, target run and
attempt, tested merge SHA and tree, and `reason`. Native `GITHUB_RUN_ID` and
`GITHUB_RUN_ATTEMPT` bind the probe to its exact Build Test caller. Reuse
requires equal HEAD and tested merge trees, one immutable merge base, and an
exact multiset of all stored messages in both tested commit ranges. Only the
validated synthetic merge message is excluded. Source and direct full root
need current green v3 proof. Incomplete evidence runs full. The probe has a
two-minute bound and ten compare pages per range; status links stay retained.

A transfer needs a consumer that understands it: the required-gates
publisher runs from the default branch, so the pull request that introduces
a transfer outcome cannot itself ride one. Its landing head must run the
gates in full, and transfers activate for later heads once the consumer
has merged.

Smoke compares the union of HEAD and immutable tested-merge endpoint deltas,
including path, mode, type, and object SHA. PR-path overlap, protected
definitions, incomplete recursive trees, and unbound source inputs run full.
Only a v3 full or directly rooted v3 reuse may seed smoke; smoke never does.

### pr-plan

With native `GITHUB_RUN_ID` and `GITHUB_RUN_ATTEMPT` set to the exact Build Test caller (CI supplies them; local diagnosis must export real caller values), `ci-gates pr-plan --registry specs/ci-gates.v1.yaml --repo-root . --repo eshu-hq/eshu --pr 42 --head-sha <sha>` emits JSON schema v2. It retains HEAD `tree` and adds `target_run_id`, `target_run_attempt`, `merge_sha`, `merge_tree`, and direct `source_full_sha` alongside mode, selection, and reason.
Use one trusted default-branch checkout for the registry, workflows, and optional `specs/ci-pr-workflows.d/*.{yml,yaml}` callable-leaf fragments; each fragment uses schema v1 and must match its callable file. Distinct workflow files cannot share a `call-<stem>` identity.
`full` selects every applicable synchronize workflow and local job ID, including non-gate jobs; opened-only and labeled-only workflows stay outside it.
`reuse` selects zero leaf jobs only after bound v3 proof. `smoke` emits the bound source, fast gate IDs, dependency-closed fast jobs, and transfer-aware Go complete jobs; uncertain ownership, changed definitions, and truncated paths fall back to `full`.
Missing or malformed output fails; the command reports a plan but does not dispatch it.
The awaiter accepts direct checks and the fixed `Build Test / call-<workflow filename stem> / <check>` alias for `.yml` or `.yaml` leaves. Both identities must be green if both ran. Caller results bind to the current attempt of `.github/workflows/test.yml` for the requested PR and head; missing run ownership stays pending. Once fragments deploy, the awaiter requires `Build Test / pr-plan`, including before a reuse transfer, and rejects a trusted `test.yml` that cannot produce that check.
For fork runs whose GitHub REST `pull_requests` field is explicitly empty, caller ownership requires every referenced workflow to be local and bound to the requested PR merge ref and one immutable merge commit whose second parent is the requested head. Missing or inconsistent evidence cannot satisfy a called check.

### await

```bash
ci-gates await \
  --registry specs/ci-gates.v1.yaml \
  --repo-root /trusted/default-branch/checkout \
  --repo eshu-hq/eshu \
  --pr 42 \
  --head-sha <exact-pr-head> \
  --target-run-id <Build-Test-run-id> \
  --target-run-attempt <attempt> \
  --proof-file <trusted-output-path>
```

The publisher issues v3 status only after verifying that exact caller attempt
and its selected work; legacy full success can remain unbound.

Used by the trusted `required-gates-complete` publisher. It verifies the pull
request head, fetches every changed file, selects all matching blocking gates,
resolves exact workflow/check identities from the trusted checkout, and polls
until they pass. Failed, neutral, missing, and timed-out selected checks fail
closed, and so does a gate GitHub skipped for its own reasons -- see the skip
rule below. A selected check that never produced a verdict fails closed too,
but is not called a gate failure
([#6189](https://github.com/eshu-hq/eshu/issues/6189)): that is infrastructure
state, not a gate result, and calling it "A required gate failed" is what
teaches people to read a red required status as noise. Once every selected gate
is terminal and at least one never produced a verdict, await exits 13 and the
publisher posts `error` naming the re-run.

`main` merges through a GitHub merge queue, so the publisher also aggregates
queue entries. A merge group has no pull request of its own (it can carry
several), so it is addressed by its commit:

```bash
ci-gates await \
  --registry specs/ci-gates.v1.yaml \
  --repo-root /trusted/default-branch/checkout \
  --repo eshu-hq/eshu \
  --event merge_group \
  --base-ref main \
  --merge-group-branch gh-readonly-queue/main/pr-<n>-<base-sha> \
  --head-sha <merge-group-commit>
```

`--merge-group-branch` is the source run's `head_branch` (the workflow passes
`workflow_run.head_branch`). Its trailing SHA is the group's fixed parent
commit, and `--base-ref` must match the branch's base segment. Changed paths
come from a three-dot compare of that base SHA against the group commit, never
against the moving `--base-ref` branch: once the queue merges the group,
`main` is the group head and a compare against it is empty, which made a late
run publish `error` on main's tip (#7281). A branch that carries no base SHA
fails closed with its own error, and an empty diff against the real base still
fails; neither selects zero gates and passes. A compare at the API's
300-file cap selects every blocking gate, which is safe only because
`ci-gates validate` requires every blocking job to run (never be SKIPPED) on
`merge_group`. Check rows are the commit's check
runs, joined to the newest `merge_group` workflow run per workflow name, and
only `merge_group` rows (and `merge_group` run conclusions) can satisfy a gate:
a green pull-request row tested the PR head, not the merge. There is no head
re-verification; a queue commit never moves. `--event` defaults to
`pull_request`, which requires `--pr`; `merge_group` rejects `--pr`.

A failed rollup row is not yet a failed gate
([#8053](https://github.com/eshu-hq/eshu/issues/8053)). The pull-request poll
reads `gh pr checks`, which reports check runs by name on the commit with no
event affinity: when two `pull_request` events run on one head, the rollup can
surface a FAILURE row from the superseded, cancelled event while the newest
event is still running -- or green. Before judging a failure, the aggregate
attributes each failed gate to the newest workflow run for the commit (the
same newest-by-id, suite-joined rows the merge-group poll reads) and judges
the newest run's verdict instead: a job that failed in the newest run is a
genuine failure; a job the newest run passed has its stale row ignored; a job
the newest run has no verdict for yet keeps waiting, so a later aggregate
reads the newest check runs. Anything the attribution cannot decide fails
closed on the reported row. Confirmed failure lines name the workflow run id
that was judged, so the log says which event's verdict a failure came from.

Five shapes qualify, and they cost different things to recognise:

- **Cancelled**, detected from either `state=CANCELLED` or `bucket=cancel`,
  because the runner's `gh` version is not pinned and older releases folded
  cancellations into the `fail` bucket.
- **Stale**, detected from `state=STALE` -- a conclusion only GitHub sets, on a
  check run it orphaned. gh reports it in the `pending` bucket, so the
  aggregate has to test for it *before* the pending bucket; otherwise it waits
  out the full timeout on a check that will never complete and publishes
  nothing, stranding the status on `pending` with no red check to act on.
- **Skipped because the run that owned the job was cancelled.** This one is
  ambiguous and is the only case that costs an API call: GitHub reports the
  same `SKIPPED` conclusion whether a `needs:` dependency was cancelled or the
  job's own `if:` excluded it. The aggregate reads the owning workflow run's
  conclusion (`actions: read`, already granted) and treats the skip as a
  cancellation artifact only when that run was cancelled. A run that exists but
  has **not concluded** is neither: that is the window the `gh run rerun`
  repair passes through, where the replacement run is executing but its check
  runs have not yet replaced the cancelled run's in the rollup. Calling it
  "cancelled" would publish `error` against a run that may still pass, and
  calling it "not cancelled" would publish "A required gate failed" against a
  run that has not failed, so the aggregate keeps waiting instead. That wait
  terminates: the replacement run's own completion re-triggers the aggregate
  with a rollup it can decide. A workflow with no run on this head at all is
  unknown, not in flight, and keeps failing closed.
- **Missing entirely because the run was cancelled before the job existed.**
  Cancel a run early enough and GitHub never creates the job's check run, so
  `gh pr checks` reports nothing for it and the gate matches no row at all.
  Waiting cannot terminate -- nothing will ever create that check -- so before
  this the aggregate timed out, exited 11, published nothing, and left the
  status on `pending` with no red to act on. It is resolved from the same
  owning-run conclusion the skipped shape uses. **A check missing for any
  other reason keeps the aggregate waiting**, never resolves: a run that
  finished without producing the job is a real disagreement between the
  registry and the workflow, a workflow with no run on this head is unknown,
  and a failed lookup is both. Only a `cancelled` owning run turns a missing
  check into a verdict.
- **Failed inside a run that concluded `cancelled`.** An `if: always()`
  downstream job -- the golden-corpus `differential`, whose `needs:` capture
  jobs were cancelled -- still runs, finds nothing staged, and records
  FAILURE on a cancelled run. That row is cancelled infrastructure, not a gate
  result, and joins the `error` arm with the shapes above. A FAILURE under any
  other run conclusion, or under an unreadable one, keeps failing closed.

  Its lookup is deferred while any selected check is genuinely still running,
  which keeps it off the common path: early in a head's life most selected
  gates have no row yet, and asking then would put the call on nearly every
  poll of nearly every aggregate. Deferring is free -- the aggregate waits
  either way until those checks finish -- and cannot strand the head, because
  the next poll after they finish asks. `STALE` is excluded from "still
  running" for this purpose, since it arrives in gh's `pending` bucket while
  being entirely terminal.

**A gate skipped for its own reasons still publishes `failure`.** The registry
selected it for these paths, so a skip the workflow chose is a real
disagreement about whether the gate should have run. The lookup is made when a
selected check is `SKIPPED`, `MISSING` with nothing still running, or `FAILED`
-- a failure verdict needs its owning run's conclusion before it can be told
apart from a superseded run's -- and if it fails the gate stays a failure; it
degrades to the older behaviour, never to a pass. `NEUTRAL` shares gh's
`skipping` bucket but is a conclusion a job reached, so it fails closed
unconditionally.

A cancellation alongside a still-running gate keeps waiting, so a gate
that goes genuinely red still publishes `failure`. Renames select against both
the old and new path, so moving a file out of a gated tree cannot bypass its
verifier. It verifies the head again before returning success. Pending reads
back off from 30 seconds to five minutes. Per-head workflow concurrency keeps
one aggregate running and retains only the latest pending run. The retained run
starts after the active poller, posts pending before setup, and recomputes the
current check set. This avoids a high steady-state API polling rate. The
polling component can add up to five minutes before observing a newly completed
check; Actions scheduling, runner allocation, and serialized pending-run
startup can add further delay.

The exit code is the contract with the `case "${AGGREGATE_CODE}"` arms in
`.github/workflows/required-gates.yml`, and only `10` may publish `failure`:

| Exit | Meaning | Published status |
| ---: | --- | --- |
| `0` | every selected blocking gate passed | `success` |
| `10` | a selected gate concluded failure | `failure` |
| `11` | selected gates still running (timeout or superseded run) | nothing; the status stays pending for the next run |
| `12` | aggregation could not reach a verdict (API error, bad token, unreadable registry) | `error` |
| `13` | every selected gate is terminal and at least one never produced a verdict (cancelled, stale, skipped by its run's cancellation, or missing because that run was cancelled before the job existed) | `error` |
| `14` | verdict transferred from a tree-identical, full-backed previous head (#8617 reuse) | `success`, with a versioned full-backed description |
| `15` | fast subset passed on a clean rebase, heavy verdicts transferred (#8617 smoke) | `success`, with a description that names the smoke shape |

Codes start at `10` so a `go build` failure (`1`) or a usage error (`2`) cannot
be mistaken for a gate result. `internal/cigates` re-declares `11`, `13`,
`14`, and `15` to validate those workflow arms statically;
`TestStillRunningCodeMatchesAwaitContract`,
`TestGateCancelledCodeMatchesAwaitContract`, and
`TestPublisherMirrorsEveryAwaitExitCode` pin the mirrors against this
package's constants, the last covering the `15` smoke mirror as well.

### queue-select

```bash
ci-gates queue-select \
  --registry specs/ci-gates.v1.yaml \
  --trusted-registry /tmp/default-branch-ci-gates.v1.yaml \
  --repo-root . --repo eshu-hq/eshu --base-ref main \
  --merge-group-branch gh-readonly-queue/main/pr-42-<base-sha> \
  --head-sha <merge-group-commit> --workflow test.yml \
  [--job <registry-ci-job-or-concrete-check-name>]
```

Returns one JSON object: `{"selected":true,"jobs":["go-core"],"gates":["go-build"],"truncated":false}`.
`jobs` contains registry `ci.job` identities, including a matrix parent. `--job`
narrows the result by that identity or a concrete `ci.check_names` entry.
An unselected but known workflow returns `selected:false` with empty arrays.
Unknown workflow or job ownership exits nonzero, as do an empty or unreadable
compare and a malformed queue branch.

The selector shares `await`'s GitHub compare and fixed base SHA from the queue
branch. It matches both names of a renamed file. The optional trusted registry
unions its selected rows with the head registry, so an unmerged registry edit
cannot remove a check required by the default-branch publisher. A compare at
the API's 300-file cap, an edit to this workflow file, or an edit to the gate
registry selects every gate owned by the requested workflow. Both blocking and
advisory CI rows count, including gates with no local command. The command
selects only; it does not run or await jobs.

### contexts

```bash
ci-gates contexts --registry specs/ci-gates.v1.yaml [--json] [--ruleset-only]
```

Prints the required-status manifest. JSON adds each context's pinned GitHub App integration ID and `ruleset_required`; `--ruleset-only` drops entries with `ruleset_required: false`, as the live-rules verifier and `ci-gates pre-enqueue-check` do.
`await`, `reuse` and `pr-plan` keep the full list on purpose (#9094): they judge a previous head, and the aggregate's status description is the proof they transfer (`transferProofContexts`).

### validate

```bash
ci-gates validate \
  --registry specs/ci-gates.v1.yaml \
  [--repo-root /path/to/repo] \
  [--drift]
```

Checks that every script (`command` and `test_command`) and workflow file
referenced by the registry exists on disk. Exits non-zero and prints each broken
reference. Used by `scripts/verify-ci-gates-registry.sh`.

It also runs `DescriptionCheck` ([#7337](https://github.com/eshu-hq/eshu/issues/7337)):
every gate must declare a `layer` and a one-line `purpose` of at most 160
characters, and a blocking gate cannot be in the `secondary` layer.

With `--drift` ([#4220](https://github.com/eshu-hq/eshu/issues/4220)) it also
runs the hook/preflight/workflow lockstep check: every local pre-commit hook
must map to a gate `hook_id` or a `hygiene_hooks` entry, every gate `hook_id`
must exist at a tier-consistent stage, and every workflow must be a gate
`ci.workflow` or a `non_gate_workflows` entry. Used by the `gate-registry-drift`
pre-commit hook and the `verify-ci-gate-registry.yml` workflow. The same drift check proves the shared generated leaf filters match their specs inputs (`leaffilters.go`); regenerate with `ci-gates generate-leaf-filters --repo-root` ([#10980](https://github.com/eshu-hq/eshu/issues/10980)).

### uncovered

```bash
ci-gates uncovered \
  --registry specs/ci-gates.v1.yaml \
  --category race \
  --tier pre-pr \
  [--base origin/main] \
  [--paths-from paths.txt | --paths-from -]
```

Prints the changed paths that no locally-runnable gate in the requested
categories (at tier ≤ ceiling) covers via a trigger. `make pre-pr`'s scoped race
lane ([#4215](https://github.com/eshu-hq/eshu/issues/4215)) uses `--category race`
to race exactly the changed packages no race gate already runs — so it never
double-races a registry-owned package (graph-write or replay), and the exclusion
is derived from the registry rather than a hard-coded list. A CI-only gate (no
local command) does not count as covering.

### layers

```bash
ci-gates layers --registry specs/ci-gates.v1.yaml
```

Prints the "Gates by layer" section of `docs/internal/gates/registry.md`
([#7337](https://github.com/eshu-hq/eshu/issues/7337)). There is one heading per
non-empty layer, carrying the question that layer answers, and one bullet per
gate with its id, blocking status and `purpose`. Gates without a layer are
listed last under "Unlabeled", so a missing label shows up instead of being
dropped. `scripts/generate-ci-gates-doc.sh` calls this subcommand, so the layer
questions are defined once, in `internal/cigates`. It reads the registry only
and changes nothing.

### fragments and compare

```bash
ci-gates fragments --registry specs/ci-gates.v1.yaml
ci-gates compare --left specs/ci-gates.v1.yaml --right /tmp/ci-gates-flat.yaml
```

`fragments` prints the ordered paths accepted by the production loader, one per line, and prints nothing for a validated flat registry. `compare` loads both registries and verifies every gate, required check, hygiene hook, and non-gate workflow regardless of flat vs. fragment layout.

### telemetry-coverage

```bash
ci-gates telemetry-coverage [--repo-root ..] [--base <ref>]
```

Runs the X2 telemetry-coverage static-analysis gate (`internal/devcmd/ci-gates/telemetrycov`): verifies bidirectional agreement between `docs/internal/observability/telemetry-coverage*.md` and `go/internal/telemetry/instruments.go`, checks newly added stage-owner Go files, validates stage-table row shape/targets, verifies synchronous instrument emission references, and checks histogram bucket boundaries.

### pre-enqueue-check

```bash
ci-gates pre-enqueue-check [--repo-root ..] [--dispositioned <context>=<issue-or-reason>]... <pr-number> <expected-head-sha>
```

Runs the read-only, fail-closed eight-arm pre-merge check (`internal/devcmd/ci-gates/preenqueue`): `pr-state`, `merge-main`, `merge-queue`, `checks`, `threads`, `body`, `shape`, and `closing`. Exits `0` when all eight arms pass, `1` when any arm fails, and `2` on usage or setup errors.

## Thin shell wrappers

| Script | Purpose |
| --- | --- |
| `scripts/dev/select-gates.sh` | `select` subcommand wrapper |
| `scripts/dev/run-selected-gates.sh` | `run` subcommand wrapper |
| `scripts/verify-ci-gates-registry.sh` | `validate` subcommand wrapper (CI integrity gate) |

## Ownership boundary

This command owns CLI parsing, Git/GitHub boundary calls, polling, and output
formatting. Selection, required-gate evaluation, validation, and glob matching
live in `internal/cigates`. `await` and `queue-select` require network access
and GitHub credentials; the other subcommands remain hermetic. This command does not own
fact emission, graph writes, or telemetry.

## Tests

```bash
cd go && go test ./internal/devcmd/ci-gates/ -count=1
```
