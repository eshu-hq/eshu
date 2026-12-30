# Main Health Watcher

`.github/workflows/health-alarms.yml` tells the team when `main` is red. Before it
existed, a required workflow could fail on `main` after two green pull requests
merged and nobody was told: a guard-test red stayed open for 4h44m and was found
by PR authors, and the scheduled ruleset verifier failed on every run with no
owner (#7111).

## What it does

After a required workflow completes on `main`, and every 6 hours as a
backstop, the watcher judges the newest commit on `main` (never the commit of
whichever workflow woke it up) and publishes a `main-health` commit status:

| Verdict | Condition | Issue | Status |
| --- | --- | --- | --- |
| red | a required workflow's latest run on the tip failed in a blocking job, or the newest completed scheduled `Required Gates` ruleset verification (in a page of 10, by `created_at`, and no older than 12h) did not succeed | open or update the single `main is red @<sha>` issue; comment on it when the set of blocking reds changes | `failure` |
| green | every required workflow that ran on the tip succeeded or failed only in advisory jobs, none is running, the sentinel workflow has a verdict, and the ruleset verification is fresh and passing | close the open issue | `success`, naming any advisory failure |
| pending | a required workflow is still running, or the source workflow has not registered yet | unchanged | `pending` |
| unknown | a required run was cancelled and never re-run, a run listing came back truncated, or the ruleset verification is missing, has no `created_at`, or is older than 12h | unchanged | `error` |

"Latest run" is judged per triggering event, because one workflow can carry
more than one verdict on a commit. Security Scan's `push` run scans the tree,
and its `workflow_run` run (fired when `Publish Image and Helm Chart`
completes) scans the published image. A failed image scan is judged as its
own verdict even though the push run passed, and a red run of one event is
never hidden by a newer green run of another event. While the image scan's
registry gate (`trivy-image`) is `blocking: false`, that failure is advisory:
`main` stays green with an advisory note (see below). It would make `main`
red if the gate became blocking. The runs that count are `push`, `schedule`,
and `workflow_run` runs on the tip. Pull-request and merge-queue runs never
count. A fully skipped run has no verdict, so it never hides an earlier failed
run of the same event.

GitHub reports a `workflow_run` run with `head_branch: main` and `main`'s
HEAD at creation as its `head_sha`, whatever fired it: a pull-request,
merge-queue, or release-tag run of Publish, or a late Publish of an older
commit. Its own `head_sha` therefore does not say which image it scanned.
Security Scan stamps the triggering run into its run name
(`Security Scan: triggered by <branch> @ <sha>`, from `run-name` in
`security-scan.yml`), the only place a run listing exposes it. The watcher
judges a `workflow_run` run only when that stamp is `main @ <tip>`, so a
newer successful scan of a release tag's image, or of an older commit's
image, cannot supersede a failed scan of the tip's `:main` image. A run
without the stamp (one from before the stamp existed) falls back to its own
`head_sha`. Pull-request and merge-queue origins are also skipped by the
image scan's own condition in `security-scan.yml`.

## Blocking and advisory failures

Only blocking failures make `main` red. Which failures block is derived from
`specs/ci-gates.v1.yaml`, the registry's `blocking` field, and is never
listed by hand; that is the source-of-truth ruling for #7111, so no separate
policy decision is involved. For each failed run the watcher reads
its failed jobs and looks each one up in `specs/ci-gates.v1.yaml`: a gate
claims a job when its `ci.workflow` is the run's workflow file and its
`ci.job` equals the job name, lists it in `ci.check_names`, or is the matrix
prefix of a `job (...)` name. A failed run is advisory only when every failed
job is claimed, and every gate that claims it says `blocking: false`.
Anything else is blocking: a job no gate claims, or a failed run whose jobs
cannot be read. The rule fails closed so that a gap in the registry cannot
hide a red.

Advisory failures never change red or green. They are listed in an
"Advisory failures" section of the open issue and named in the `main-health`
status. Today that covers the Trivy image scan (`trivy-image`, which is
post-publish evidence and cannot block a merge), so a chronic image-scan
failure alone leaves `main` green with an advisory note.

The scheduled ruleset verification (`verify-live-ruleset` in
`required-gates.yml`) does not go through the registry lookup at all: it is
not a registry gate, and the watcher treats it as blocking unconditionally.
It checks that the live ruleset still requires the checks the registry
declares, so a failure means merge protection itself may have drifted, and
nothing in the registry could make that advisory.

The ruleset probe fails closed. Only a `success` conclusion proves the
ruleset matches, so any other conclusion of the newest completed scheduled
run is red, including `failure`, `timed_out`, `startup_failure`, and
`cancelled`: none of them ruled drift out. The issue names the conclusion.

The probe reads one page of 10 completed scheduled runs and takes the newest by
`created_at`, not the first row. The GitHub listing has returned a nine-day-old
failing run on one call and the current success on the next three (#7430,
#7448), so a single row is not evidence. The cause of that instability is not
known. The verifier runs every 6 hours, so a newest run older than 12 hours (or
with no `created_at`) is no evidence either way. The 12 hours is a heuristic:
scheduled runs have been created up to about 13.8 hours apart, so a healthy
repository can briefly read unknown. That only leaves the status at `error`; it
never opens an issue or turns red. The summary line carries `ruleset_stale` and
`ruleset_age_s`. In that case the verdict is unknown, the status says the
verification is older than 12h, and an open issue is left alone. If no
scheduled run has completed yet (a new repository), the verdict is likewise
unknown, never green.

The issue body records the current set of blocking reds in a hidden marker.
When a later evaluation finds a different set, with a new red added or a red
cleared while others remain, the watcher posts a comment naming what changed
alongside the body edit. An issue edit alone notifies nobody. An unchanged
set, or a change only among advisory failures, posts no comment. Only names
the policy can produce are read back from the marker.

The scheduled ruleset verification is not tied to one commit. Its latest
result stays in force until the next scheduled `Required Gates` run, so if
that run did not succeed, the first evaluation after the watcher lands opens an issue
even when every workflow on the tip is green. That is intended (#7111): the
ruleset has drifted and someone needs to know.

The issue carries the label `main-health` and a hidden body marker, is pinned
on a best-effort basis, and
lists each failing workflow with its run, job, failed step, and one verdict line
taken from the job log. A `verify-live-ruleset` failure appears in the same
issue. A newer red commit retitles and rewrites the one open issue; it never
opens a second one, and any duplicate found is closed. A newer green commit
closes it. The watcher only manages issues that carry its body marker. An
unrelated issue that someone labels `main-health` is never edited or closed.

The watcher exits 0 whenever the evaluation finished, so a red `main` does not
add a red row for the watcher itself.

## Cost, concurrency and trust

Each evaluation makes a fixed number of API calls, whatever the history
length. It reads the commit and makes one ruleset probe that asks for a single
run. It lists the tip's runs once per event, filtered by the server
(`head_sha`, `branch=main`, `event`), and lists `workflow_run` runs once per
required workflow file that declares that trigger. It then reads the open
issues and the tip's statuses. If a listing returns fewer runs than its
`total_count`, the verdict can still be red but is never green.

The concurrency group is set on the job, not the workflow. GitHub documents
a workflow-level group as applying to the whole run and keeps one pending
entry per group, so a run whose only job the guard skips could have taken
the pending slot and evicted a queued live evaluation. Neither that nor the
fix was measured. Setting the group on the job rests on an assumption: that
GitHub evaluates a job's `if:` before placing the job in its concurrency
group, so a skipped job never takes the pending slot. If that assumption is
wrong, the cost is bounded. The evicted evaluation is replaced by the next
required-workflow completion on `main`, or at the latest by the 6-hour cron.
Every evaluation judges the current tip, so no verdict stays stuck. Live
evaluations never cancel each other in progress. A newer pending live evaluation replaces an older pending one, and
both judge the current tip of `main` when they start. A dry-run dispatch uses
a separate group, so it cannot evict or wait behind a live run.

`Required Gates` is not a trigger. Every one of its publisher runs, including
those for pull requests and the merge queue, reports `head_branch: main`; about
18 a minute were measured. Its scheduled ruleset verification (cron
`17 */6 * * *`) is read on every evaluation, and the watcher's own schedule
(`47 */6 * * *`) runs 30 minutes after it.

The job guard is an allow-list. Only the schedule, a manual dispatch, or a
completed `push`, `schedule`, or `workflow_run` run of `main` in this
repository wakes the watcher. The mirror evaluates the guard against fork,
pull-request, `pull_request_target`, `issue_comment`, and merge-queue contexts.

Every GitHub call in the script goes through three read helpers or the one
`write` helper, and `write` returns before calling `gh` in dry-run mode. The
mirror fails if a `gh` call appears anywhere else, and it runs dry-run on the
open, update, duplicate-close, close, and status paths.

## Where the required workflows come from

Nothing is listed in the script. The required workflows are the watcher's own
wake list: `.github/workflows/health-alarms.yml` `on.workflow_run.workflows`,
read by `required_workflows` in `scripts/lib/main-health-policy.sh`.
`workflow_run` cannot take a computed list, so the watcher workflow repeats
the names, and the wake list is the judged list. The mirror below fails when
that list differs from the list the script judges
(`scripts/ci/main-health.sh --print-required`), when a judged name is not a
real workflow file's `.name`, or when it names `Required Gates` itself. The
sentinel is the registry's required-status workflow file
(`specs/ci-gates.v1.yaml` `required_status_checks[].workflow`, the Go
umbrellas' workflow) resolved through that file's `.name` (`Build Test`); it
anchors only the source-has-a-verdict pending check. The ruleset workflow is
the file whose jobs contain `verify-live-ruleset`. An empty derivation of any
of the three exits the watcher non-zero before any issue or status write, so
a red `main` is never judged against an empty set.

## Prove it locally

```bash
bash scripts/test-main-health.sh
```

The mirror runs the script against a fake `gh` that applies the Actions API
query filters. The fake serves recorded JSON for red, green, flapping (rerun
attempt), newer-commit-supersedes-older-red, pending, cancelled,
path-filtered, duplicate-issue, truncated-listing, and ruleset-verifier
shapes. It also serves Security Scan's image-scan shape recorded from `main`
at `022c9bd255` (advisory alone, and next to a blocking red), a red that
beats a newer green of another event, unregistered and unreadable failed
jobs, and changed, unchanged, cleared, and forged red-set markers. The mirror
asserts which writes were and were not attempted
and how many calls one evaluation makes. It is registered as the
`main-health-watcher` gate.

## Check it against real GitHub

The mirror cannot prove GitHub's behavior: the shape of the live API payloads,
whether the workflow token may pin an issue, or that `workflow_run` fires. After
merge, run `Health Alarms` from the Actions tab (`Run workflow`, selecting
`task` `main-health` or `all`; `dry_run` is on by default). The log prints the decision line
`main-health: sha=... state=... action=...` and each `DRY-RUN would:` write
without making one. Then run it once with `dry_run` off on a red `main` (or after
a deliberately red commit) to see the issue and status appear.
