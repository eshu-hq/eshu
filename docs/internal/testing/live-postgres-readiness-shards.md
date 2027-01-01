# Live PostgreSQL readiness shards

The `live-postgres-readiness` workflow runs the enrolled PostgreSQL proofs in
eight parallel jobs, cut from `specs/generated/live-postgres-readiness-weights.v2.json`
(present since #9240). Each job keeps the 30-minute cap (1800 s). This page
explains the cut.

## How the cut works

The trusted PR planner reads the frozen inventory on the default branch.
During the matrix helper rollout, that inventory can select
`live-postgres-readiness-shards` without naming the new
`readiness-plan` helper. The helper therefore runs on a PR when either
its own job ID or its dependent shard job ID is selected. The caller
still skips the workflow in reuse mode, and a smoke plan that excludes
the shards does not start the helper. The aggregate fails if a selected
plan or shard fails or skips.

The plan is the flat `package|test` list from
`live_postgres_readiness_results.py list-packages`, in canonical inventory
order. `scripts/lib/live_postgres_readiness_weights.py` reads the committed model
and cuts the plan into eight contiguous slices using measured first-use and
repeat-row costs and the guard-constrained objective. Every proof is in
exactly one slice. A new test enters the plan at its inventory position and
the cut moves with it, so no one edits a pinned table.

The runner (`plan` and `report`) and the aggregate (`verify` and `select`) all
call the same cut function with the same weights file from the same checkout.
The aggregate requires exactly eight reports to be the exact union of the
plan. A report cut under different weights fails with `plan mismatch`.

## What the prediction counts

`specs/generated/live-postgres-readiness-weights.v2.json` holds the cost model,
in tenths of a second so the cut is identical on every machine. The v2 model
distinguishes the first use of a package from each later runner row. Its job
score adds fixed and cold costs,
every test price, one first-use price per package, and one repeat price for
every further row of that package. The model gate keeps each predicted job at
or below 1440 s, spread within 15%, and defaults within 40 tests and 2
packages. These modeled bounds do not guarantee an observed 1800 s wall time.

Each runner row is one `go test -json -count=1 -timeout=15m` invocation, and
the splitter admits a row by what that 900 s clock times. `go help testflag`
says the timeout panics "if a test binary runs longer than duration d", so
compile and link finish before the clock starts: a cold-cache shim with
`-timeout=3s` and a 2.4 s test took 10.2 s of wall time and passed. A row's
admission price is therefore its test prices plus the package repeat price
(the in-binary link, start, `TestMain`, and teardown residual), with no cold
or first-use cost; the job score charges those build costs once (#9348).
Before #9348 the splitter charged cold, first-use, and test prices to every
row, so a row could fail on compile time the clock never sees. The row budget
is the clock divided by the largest measured/predicted test-time ratio, on rows
predicted at 150 s or more. #9348 measured 17 green five-shard main runs on the
weights before the #9436 refit: the repeat residual had a median of 11.5 s
(n=157), a shard's first `./internal/storage/postgres` row paid 336 to 655 s of
build before its first test, and the ratio was p50 1.00, p95 1.16, p99 1.26,
and max 1.33 (n=188). That set the budget to 675 s, 75% of the clock. #9469
re-measured the ratio on the refit weights with the same method:

| Runs (refit weights) | Rows | p50 | p95 | p99 | Max |
| --- | --- | --- | --- | --- | --- |
| Refit pair 40672571941 and 40687668044 (in-sample) | 16 | 1.00 | 1.23 | 1.28 | 1.29 |
| 10 green main runs, 40753558584 to 40818333400 | 61 | 1.06 | 1.43 | 1.46 | 1.48 |

The worst historical row, 13 internal/query/admin tests (since extracted to `eshu-api`) in shard 1, was predicted at
196.1 s and ran 289.6 s. The row budget is now 608 s: 900 / 1.48, rounded down.
A 608 s row prices about 593.6 s of tests plus the 14.4 s repeat price. The
joint worst case, the maximum ratio and the largest residual #9348 measured
(19.1 s) on one row, is about 898 s. If a row still overruns, the 900 s clock
fails that shard loudly and the next refit adjusts the prices. A single test
priced above the budget cannot be split and fails the gate.

## Gates

`python3 scripts/tests/test-live-postgres-readiness-shards.py` runs in the hermetic
job. The budget, drift, seeded-overflow, and appended-tail cases
(`scripts/lib/live_postgres_readiness_weights_budget_cases.py`) load the
model the way the workflow's `matrix` step does: the committed default path,
v2 and eight shards. Their first case fails if the contract's model or shard
count differs from the `matrix` output or from the committed v2 `shard_count`.
Before #9100 these cases ran on the v1 four-shard cut while CI ran five shards.

The statements below about eight jobs, eight-shard cuts, and the "no shard
partition fits the job budget" error describe the v2 model. Three cases
assert v2-only results and skip, with a stated reason, only when a caller
passes an explicit v1 model: the drift-survives-a-rejected-plan case and
the appended-tail case here, and the planted 800 s lone-test case in
`scripts/lib/live_postgres_readiness_row_clock_cases.py`. They never skip on
the committed v2 default: a loader that returned v1 then fails them. Every
other case runs on the loaded model.

The planted cases do not plant a fixed size on the live plan (#9371): a fixed
plant there measures the live plan's remaining headroom and its package lumps,
not the model. When #9371 landed, the old 10 x 20 s appended tail sat in a
window where, under a later-rejected refit candidate, no five-shard cut met
both budgets (shard 5 holding one `./internal/storage/postgres` row cost
1447.0 s there, over budget; 1421.3 s under the committed weights, so that
tail passed). Every weight set has such a window, at its own sizes
([The live-plan spread window](#the-live-plan-spread-window)).
A PR that added eight live tests also
failed the old seeded case with "no shard partition fits the job budget",
while the live plan itself still fit. Each case now asserts what it is named for:

- The appended-tail case prices ten tail tests to fill the last shard's own headroom
  on the live cut, then requires a clean budget and every job at or under 1440 s. A tail
  whose test seconds pass the eight jobs' combined budget must still fail with "no shard partition fits the job budget".
- The seeded case runs on a fixed synthetic plan of 20 packages x 20 tests with round
  prices: 20 tests at 60 s seeded into the first package push the eight-way count split to
  1820 s, past the 1800 s cap, and the weighted cut holds every job at 1010 s, under 1440 s.
  The live count split and the live fit are still asserted, unseeded, on the live plan.
- The drift cases (#10171) measure what a change adds, not the pool: 41 added
  unpriced tests fail with "41 tests this change adds have no weight (limit
  40)", and 3 pass whatever the pool holds. `drift_report` no longer raises
  when the budget rejects the cut: it prices repeat rows on the whole plan.
  A PR that breaks both the drift limit and the budget sees both errors.

The live plan can still fail the 15% spread at some sizes. The live-plan fit
case reports it. When the live plan is inside the window, both the live-fit
case and the appended-tail case fail with the same spread error.
[The live-plan spread window](#the-live-plan-spread-window)
gives the sizes, the cause, and what to do. The v1 cut mechanics (fixed-plan balance, cut cache, malformed files, union
under changed weights) stay in `live_postgres_readiness_balance_cases.py`.
The suite fails when:

- any shard's predicted job seconds pass 80% of the 1800 s cap (1440 s). Adding
  tests without refreshing the weights is caught here once the defaults stop
  covering them. The 20% headroom is the model's error band. Replayed with the
  shipped weights against what each shard actually ran, five weighted-cut
  waves miss by -21% to +67% (prediction minus measurement, as a share of the
  measurement): runs 40071537963 (+14.3/+17.1/-5.0/-19.8), 40078812653
  (+66.9/-4.2/-2.9/+0.8), 40157207251 (+17.3/-5.2/-15.2/-20.7), 40177924581
  (+30.8/-9.4/-1.5/+12.7), and refit-cut run 40197054198 (+19.9/+13.4/+20.1/+10.4)
  (shards 1 to 4). The two fit waves are in the
  sample, so treat the
  band as a floor. The extremes land on identical content: shard 1's 91 tests
  score +14.3% on one wave and +66.9% on another (1242 s, then 851 s
  measured), so the band is runner variance the fit never saw, not model bias.
  At the -21% end a 1440 s prediction runs about 1740 s, still under the cap.
  Runner speed adds noise on top. On one layout
  and plan, shard 1 took 1129 s in run 40057201268 and 1568 s in run
  40057373740 (+39%), and its summed test seconds rose from 598 to 841 (+41%),
  which fits a slower runner. At +39% a shard predicted above about 1296 s
  crosses the 1800 s cap, so the 80% rule (1.25x) does not cover that spread by
  itself. The cut's worst predicted shard can sit above that line, so read the
  first CI wave on the new cut, and refresh the weights from it, before
  relaxing anything. The weighted-cut waves measured 851 to 1572 s (shards 1 to 4);
  the first refit-cut wave (run 40197054198) measured 1052 to 1150 s, and every
  shard stayed under the cap. The 20%
  headroom, not the fit, is what keeps a slow runner under the cap;
- the live plan's shard spread passes 15% of the mean (the acceptance bound of
  #8930), or the cut on a fixed synthetic plan passes 1%. The fixed plan guards
  the cut itself and does not change when tests are enrolled, so an unrelated
  enrollment cannot trip it. If the live-plan bound trips, open a refit;
- the change adds more than 40 planned tests, or more than 2 planned packages,
  with no measured weight in the active model, which is
  `specs/generated/live-postgres-readiness-weights.v2.json` while that file is present
  (the drift error names the file). "Adds" means unweighted at the change's
  head and not at its base, so a pool main already carries never fails a PR
  (#10171; [base and signal](live-postgres-readiness-hermetic.md#the-weights-drift-step)).
  New tests run on the model's default prices, so a feature PR must not edit
  the weights file: review — not the gate — flags a weights edit inside a
  feature PR. Only a standalone refit PR (see below) touches the weights file;
- a v2 runner row's clock-timed price (tests plus the package repeat price)
  passes 608 s, the 900 s `go test -timeout` over the measured 1.48 tail. A
  splittable row is cut at its weight midpoint until it fits, so only a single
  test priced above 608 s trips this. The clock and the 608 s budget are pinned in
  `scripts/lib/live_postgres_readiness_row_clock_cases.py`;
- the shard job's `timeout-minutes` stops matching the 1800 s cap the gate
  uses;
- a weights file is malformed, has duplicate keys, or a non-finite or negative
  number;
- a shard report cut under other weights passes the aggregate.

## The live-plan spread window

A PR that only appends tests can trip the live-plan fit case with
`v2 predicted job spread exceeds 15% of mean`. The 1440 s budget, the 15%
spread, and the 608 s row budget are unchanged by this section. The failure
comes from the plan's package lumps, and it shows up as a window of plan sizes:
the case passes, fails for a range of appended tests, then passes again.

**Where the window is.** The snippet below counts default-priced tests
appended to the last package and prints the sizes the live-plan fit case
rejects. Every enrollment and every refit moves the window, so run it rather
than trusting a figure on this page. At `29ca2e70d5` (2026-10-31), on the #9723 pooled
refit (p75 over eight main runs, 41168142712 through 41237451303), main plans 779 tests
(16 defaults) and the fit case (608 s row budget, #9469) accepts 120 appended tests with
no failing `k` in 0..120. At `9ffd76a581` the #9519 refit (p75, nine runs) planned 749
tests (10 defaults, accepted 42, failing 43..51 and 61..69); at `622c948497` the #10108
refit (p75, runs 41911058891-41952209683) plans 838 (3 defaults), window k=0..120;
at `48a54ef86c` the #13647 refit (p75, eight warm-era runs 53048808122, 53050576980,
53094148766, 53096337891, 53102423104, 53107649368, 53117341034, 53122516282;
6->2 holdout max 1.196 on shard 3 and 1.174 on shard 8, granted a one-time
waiver for #13647; see #13801) plans 1241 tests (1 default), window `no failing k in 0..120`.

Run this
from the repository root to print the window for the checkout you are on. It
appends `k` default-priced tests to the last package, the way the appended-tail
helpers do, and asks the same `budget_errors` the live-plan fit case asks. On
your branch it counts from your PR's plan, so it gives your own headroom. To
price a candidate file, pass `Path(...)` to `wt.load_weights`. It takes about
half a minute.

```bash
python3 -I -B - <<'EOF'
import sys
sys.path.insert(0, "scripts/lib")
import live_postgres_readiness_weights as wt
from live_postgres_readiness_balance_cases import live_plan, slow_runs

weights, plan = wt.load_weights(), live_plan()
package = plan[-1].split("|")[0]
failing = [k for k in range(121) if wt.budget_errors(
    [*plan, *slow_runs(k, "TestGrow", package)], weights)]
print(f"{len(plan)} tests;",
      f"fails k={failing[0]}..{failing[-1]}" if failing else "no failing k in 0..120")
EOF
```

On the `29ca2e70d5` plan it printed `779 tests; no failing k in 0..120`.

**Why the window exists.** Five-shard-era figures at `d363d77b85`, not
re-derived on the six-shard cut. While shard 5 holds a `./internal/storage/postgres`
test, the fourth cut sits inside that package and shard 5 pays its first-use price
twice; when the tail pushes shard 5 to the 1440 s budget the cut jumps to the package
boundary (dropping ~537 s), leaving shard 5 under 85% of the mean until the tail alone lifts it back.

**Whether a valid cut exists.** An exhaustive search of every contiguous
five-shard cut, run before the #9436 refit, found that the planner accepted
exactly the plans that had a valid cut, except at the edge where a window is
about to close: there the planner can raise on a cut that another cut would
fix (#9390). The method and figures are in
. Until #9390
lands, a spread raise at the edge of a window is not proof that no cut exists.

**What to do, in order.**

1. Keep the PR's appended tail under the headroom above, and batch the
   enrollment across PRs when it is larger. Run the snippet on your branch to
   see where you stand. The drift gate also caps the tests your change leaves
   unweighted at 40, so the usable headroom is the lower of the fit window and
   40. Print the whole-plan pool, which the gate no longer caps, with:

   ```bash
   python3 -I -B -c 'import sys; sys.path.insert(0, "scripts/lib")
   import live_postgres_readiness_weights as wt
   from live_postgres_readiness_balance_cases import live_plan
   print(len(wt.drift_report(live_plan(), wt.load_weights()).defaulted_tests))'
   ```
2. Land the refit if one is due. A refit moves the window; it does not remove
   it, so check the new headroom with the snippet.
3. If your plan fails at its enrolled size, file a model-change issue. Attach
   the raise message and the plan size (the number of planned tests). A
   maintainer runs the exact search for your plan; no committed tool produces
   it yet. Do not change the budget, the spread, or the weights in a feature
   PR.

## Move to six shards

The v2 model landed in #9240 with five shards; #9460 moved it to six when the
five-leg cut saturated at about 1270 s predicted mean and shard 1 started
hitting the 30-minute cap on `main` itself (see
[When a shard is still too slow](#when-a-shard-is-still-too-slow)).

`specs/generated/live-postgres-readiness-weights.v2.json` is the committed
model, so the default matrix is `1/8` through `8/8`. The plan job computes it
from the same checkout used by the runner and aggregate. A malformed v2 file
fails the plan and the selected aggregate. A valid v2 file names all eight
checks `/8` and requires eight matching reports. The selected aggregate fails
if the plan, a shard, or report selection fails.

To produce a v2 file (the first one, or a refit), collect at least three
complete, successful `main` workflow runs with the same runner image
name, Go toolchain, Postgres image digest, proof boundaries, and cache era.
The refresher refuses a pool of fewer than three runs, so a pair of fast
draws cannot set the prices (#9470).
Runs of different inventories pool only from four runs up (see
[Inventories and cache eras](#inventories-and-cache-eras)). Save every
shard job's metadata and log. Mixed hosted-runner image versions are accepted,
and the refresher prints the version it saw on each shard. GitHub rolls hosted
images over several days and standard runners cannot pin a version. The
version is never used in pricing (#9411). Each shard job's first step prints
`lscpu | head -20 || true; nproc` so a job wall can be read against the CPU it drew
(#9532); it is output only, no gate, and the refresher ignores it. The next
refit's fixed job overhead includes the step, about 1 s (roughly 1%). Three
runs price at the
mean; four or more price at the pooled p75 (see
[Pooled refit](#pooled-refit-four-or-more-runs)).
Use the v2 refresher with the runs and an output outside the repository:

```bash
python3 scripts/lib/live_postgres_readiness_weights_refresh.py \
  --schema-version 2 --out /tmp/readiness-weights.v2.json \
  --sample RUN_ID_1=RUN_DIR_1 --sample RUN_ID_2=RUN_DIR_2 --sample RUN_ID_3=RUN_DIR_3
```

The v2 output sorts top-level keys and places two sorted table entries per
line. Re-run the command and compare the proposed file byte-for-byte before
committing it.

Review the source run and job IDs, successful terminal states, complete rows,
first-use/repeat identification, predicted row and job maxima, defaults, and
exact ordered test coverage. Then add only the sorted
`specs/generated/live-postgres-readiness-weights.v2.json` file in a standalone PR. Its
eight-way CI run is the first observed wall-time proof; diagnose a timeout or
spread failure before merging. The eight-leg model uses one more SQL runner and may consume more aggregate
runner seconds; the plan job also adds setup time. No speedup or fixed
wall-time result is promised.

## Refit the weights

A refit is a standalone bot-or-owner PR that touches only the weights file.
The budget and drift gates run on
`specs/generated/live-postgres-readiness-weights.v2.json`, so a refit must
regenerate it with the v2 refresher (see [Move to six shards](#move-to-six-shards)).
A refit is built from green `main` shard logs — never from a
feature branch, and never bundled with a feature change — so it cannot
conflict with feature work, because no feature PR touches the files. Sorted
entries keep the diff a local hunk instead of a whole-file rewrite.

Trigger a refit when the stale-weights warning appears (the pool passes 40
defaulted tests; it never fails a case), when the budget or spread cases fail,
when a shard job runs near its cap, or on a regular schedule. Either trigger
shape is acceptable; the choice is the reviewer's call on the refit PR.

**Provisional prices (#12081):** the 16 v2 `test_seconds` entries #12132 changed were single-sample maxima from runs 46600241841, 46895967757, 47314204300, 47348046148, 47348955816, 47373176081, 47395549964, 47401448435.
Superseded by the #13647 refit, which pooled eight successful warm-era `main` workflow runs (53048808122 through 53122516282) that all contain #12017.

### Pooled refit (four or more runs)

A two-run mean under-prices any test or package that drew fast in one run, and
the job that holds it then runs over its prediction (#9519). A pair of fast
draws is worse: two fast shard-1 runs priced shard 1's packages 1.4 to 1.6x
low, and the shard job reached 1797 s against an 1800 s timeout (#9470). The
refresher refuses pools of fewer than three runs, so a pair cannot set the
prices. With four or more
`--sample` runs the v2 refresher prices each per-test, first-use, and repeat
price at the p75 of the pooled samples: linear inclusive, which is
`statistics.quantiles(samples, n=100, method="inclusive")[74]`. A single sample
prices at itself. With three runs it keeps the mean. The cold-cache fit
(inverse-variance weighted), the fixed job overhead, and the defaults keep
their rules in every pool. The refresher prints the rule, the pool size, and
the pool run IDs on one `weights refresh v2: pricing ...` line; copy it into
the refit PR body.

Source history (#9473): each source run is read at its own commit. A tree
without a v2 weights file ran the four-shard v1 model. A tree with one ran the
`shard_count` that file declares (5, 6, or 8) passing every other v2 schema check.
The run's jobs must report that count; its rows are re-planned at it. A pool may
mix counts, because prices do not depend on the cut. The refit output is always
eight-shard, and the committed file, planner, CI reader and drift gates still
accept only eight.

### Inventories and cache eras

Each enrolled live test changes main's inventory, so a pool that needed one
inventory could close before it reached four runs (#9566). A pool of four or
more runs may now mix inventories. Each test of the newest run's inventory is
priced at the p75 of the runs that contain it when it has at least four
samples. A test with fewer samples is left out of `test_seconds`, so it is
priced at `default_test_seconds` and counts toward the drift gate. Tests that
the newest run no longer has are dropped. First-use, repeat, cold, and fixed
seconds still come from every run, and each run's rows are still checked
against its own commit. A mixed pool prints a
`weights refresh v2: inventories ...` line that names each defaulted test and
its sample count; copy it into the refit PR body. A three-run pool
still needs one inventory.

A pool also holds one cache era, read per shard job. A job without a
`Restore Go build cache` step is cold. The step must succeed, but
`actions/cache/restore` succeeds on a miss too, so the restore step's section
of the shard log decides: `Cache restored from key:` is warm (#9462), and
`Cache not found for input keys` is cold, because a miss compiles what a cold
run compiles. Cold residuals carry the compile time that the cache removes, so
the refresher refuses by name a pool that mixes eras, a run whose shards
differ in era, and any other restore state. It prints the era and the hit,
miss, and no-step counts on a `weights refresh v2: cache era ...` line. The
next pool is warm-era only; the measured miss rate behind that rule is
recorded in `ci-go-build-cache.md` (#9598).

A pooled refit PR must meet these gates:

- Declare the pool before the fit: every green `main` workflow run (`push`,
  `schedule`, or `workflow_dispatch`) of `postgres-and-concurrency.yml` in one
  cache era with one runner profile, at any inventory, six- or eight-shard, in
  run-ID order. The minimum is
  4 runs, there is no maximum, and no run is skipped for its outcome. If the
  pool fails the cold fit, do not re-select runs; take the failure to the
  issue.
- Time-ordered holdout: fit the pool minus its newest runs and score the
  held-out runs. The holdout fit is a refit and also needs at least three
  runs (#9470): a pool of five or more holds out its two newest runs, while
  a four-run pool holds out its single newest run and fits the oldest three.
  The all-shard maximum of observed job wall over `v2.Scorer` job
  seconds must be at most 1.15. Under the heterogeneous `ubuntu-24.04` CPU
  fleet, prefer 8+ run pools so every shard samples slower CPUs, and run
  `refit_evidence.py telemetry --check` to record per-shard CPU SKU and
  `Restore Go build cache` timings ([Holdout bound re-evaluation](#holdout-bound-re-evaluation-13801)).
- Full-pool planner on main's live plan: largest predicted job at most
  1440 s, spread within 15%, and an appended-test window of at least 38
  tests (see [The live-plan spread window](#the-live-plan-spread-window)).
  Record the measured window on this page in the refit PR. The 608 s row
  budget does not change.
- No timeout, skip, or serialization change rides along. The p90 and max were
  measured and rejected: they leave too little of the 1440 s budget.

### A feature PR that trips the drift gate

The hermetic job fails the drift check when the PR itself adds more than 40
unweighted tests. The shard jobs do not wait on it: they run with
`fail-fast: false`, so they still finish on the PR head with default prices for
the new tests. Do not commit a regenerated weights file to the feature PR —
review flags that edit, and the gate cannot tell who made it. Instead, land the
tests first in batches of at most 40, then open the standalone refit above from
green `main` logs. The feature run's shard logs still prove the new tests
pass; they just cannot feed the refit, because the refit reads only green
`main` runs.

## When a shard is still too slow

If the gate fails after a refresh, the plan no longer fits in the active shard count at
80% of the cap. Reduce the cost instead of raising the cap: split the slowest
package's proofs, cache the Go build for the storage package, or add a shard.
Raising `timeout-minutes` only hides a hang. The five-to-six move in #9460 is
the recorded precedent: five legs saturated at about 1270 s predicted mean
with no guard-legal contiguous re-cut, so the relief was a sixth shard at
unchanged prices, cap, and guards.

### Slow-draw hold

The shard plan remains at six shards with the 30-minute cap, no per-shard
retry, and no timeout raise (#9532). The earlier 1.5x slow-draw premise was
caused by cold-cache runs before the restore step and fast-draw mispricing
fixed by pooled-p75 refits.

Warm distribution (n=42, pooled-p75 weights before #12081): p50 0.960, p90 1.043, p99 1.111,
max 1.130, none over 1.15. The 1620 s figure (1800 / p99) is a modeled draw bound for
the record, NOT a gate; the operative model gate stays at 1440 s predicted. The interim
re-run rule is dropped: a future cap cancellation is recorded with cache-era lines first.

Re-measurement tripwires (any one reopens the decision; record the triggering run on
#9532 with per-shard cache hit/miss lines): warm-era cap cancellation with a restore
line; warm ratio above 1.25 or wall above 1500 s; largest predicted job above 1267 s
after any refit; cold wall above 1600 s, or 2+ fully cold runs in any 10 main runs;
any cache-era change (restore keys, toolchain, runner image family).

### Holdout bound re-evaluation (#13801)

The `1.15` all-shard job-wall holdout bound and every `#9532` tripwire stand
unchanged after measuring post-`#13647` green warm-era `main` runs on `285e68ab7f`
(`53143586243`, `53145688517`; 16/16 warm hits, uniform `ubuntu-24.04`
`20261129.29.1`, walls `668–961 s`, 0/16 tripwires) alongside all 10
identical-inventory post-`#13785` runs (`53091357927`–`53145688517`, n=80 shards,
6 CPU SKUs; `Restore Go build cache` baseline `185.1 s` from the 8-run `#13647`
pool).

| Candidate metric | Post-`#13647` `8->2` (n=16) p50 / p95 / max (>1.15) | Post-`#13785` 10-run (n=80) p50 / p95 / max (>1.15) |
| --- | --- | --- |
| A: Job wall ratio (operative `<= 1.15` gate) | 0.983 / 1.107 / 1.148 (0/16) | 0.962 / 1.121 / 1.188 (2/80) |
| B: Go test execution ratio (`tests ratio`) | 0.910 / 1.233 / 1.234 (5/16) | 0.903 / 1.214 / 1.234 (8/80) |
| B (proof step): `Run live readiness proofs` ratio | 0.932 / 1.244 / 1.244 (5/16) | 0.922 / 1.208 / 1.244 (8/80) |
| C: Wall minus `Restore Go build cache` ratio | 0.938 / 1.222 / 1.234 (5/16) | 0.930 / 1.194 / 1.234 (7/80) |

Options B and C are noisier than Option A because cache-restore duration and Go
test time are inversely correlated across the `ubuntu-24.04` fleet (`r = -0.824`
on n=16; `r = -0.529` on n=80). Older CPUs (`AMD EPYC 7763`, `Intel Xeon Platinum
8370C`, n=21) run tests slower (`tests ratio` p50 `1.056–1.097`, max `1.234`) but
restore cache `56–112 s` faster by per-CPU median (p50 `134–148 s`, min–max
`119–161 s`); newer CPUs (`AMD EPYC 9V74`, `9V45`, `Intel Xeon 6973P-C`, `8573C`,
n=59) run tests faster (p50 `0.716–0.973`) but restore slower (p50 `204–246 s`,
min–max `193–268 s`).

Stripping restore time removes that offset and exposes the full CPU spread, while
the 1800 s cap kills on total job wall. Both n=80 job-wall exceedances
(`53102437234` s3 `1.188`, `53122516282` s3 `1.181`) hit the stale unbalanced
pre-refit shard 3 (`631.5 s` predicted); on the balanced cut, `53143586243` shard
1 absorbed the same `268 s` restore at `1.069`. In `#13647`'s `6->2` split, shard
8 missed (`1.174`) because it drew `0/6` older CPUs in training before reaching
`2/8` in the 8-run pool. Reproduce with `python3 -I -B scripts/dev/readiness-refit-evidence/refit_evidence.py telemetry --check --restore-baseline-seconds 185.1 specs/generated/live-postgres-readiness-weights.v2.json <run-dirs>` (runs `53143586243 53145688517` exit 0; all 10 post-`#13785` runs `53091357927 53094148766 53096337891 53102423104 53102437234 53107649368 53117341034 53122516282 53143586243 53145688517` exit 1 on the 2/80 pre-refit shard 3 exceedances).

## Race detector

The shards run without `-race`: the runner invokes `go test` with no `-race` flag
and the workflow sets no `GOFLAGS`. Concurrency proofs are race-checked
locally only — the pre-push changed-package race lane, the `pre-pr-full`
whole-module race, and author-run `-race` — never by the required gate.

That is a measured decision (#9026), not an oversight. A local probe of
three live proofs (two concurrency plus one guard) showed `-race` slowing
test time 2.55x to 4.85x; even the smallest multiplier pushes every shard
past the 1800 s cap (the tightest no-race shard samples leave only 198 s of
headroom), and enlarged
rows would breach the 900 s per-invocation `go test` timeout. Enabling
`-race` later needs a re-split (more shards or a dedicated race lane) plus a
weights refit from `-race` measurements.
