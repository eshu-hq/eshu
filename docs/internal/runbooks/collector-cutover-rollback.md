<!-- docs-catalog
title: Collector cutover rollback
description: Runs the producer-authority rollback for a collector cutover in the safe order, checks that no two producers hold authority, and compares read truth before and after.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# Collector cutover rollback

Use this page when a collector that moved from the Eshu repository to an
external component must hand authority back to the in-tree producer, and when
you rehearse that handoff before the cutover. It covers one collector instance
set at a time: Jira (`jira`), PagerDuty (`pagerduty`), or the documentation
collector (`documentation`).

Rollback is a producer-authority transition, not a deployment reversal. The
[collector extraction policy](../gates/collector-extraction-policy.md#cutover-and-rollback)
requires that only one producer holds authority for a source scope and
generation at any moment. Putting the old Deployment back while the external
producer still holds a claim or a live grant breaks that rule.

`scripts/collector-cutover-rollback.sh` runs the six steps in order from
existing primitives. It adds no new core command. It refuses to move past a
step when the real state (pods, claim rows, grants) does not satisfy the step
before it.

## Before you start

Do these before the cutover, not during an incident. A rollback you have not
rehearsed is a guess.

- Plan to capture the truth baseline immediately before step 1, not on the day
  of the original cutover. Step 6 requires exact equality, and an old baseline
  differs wherever the source changed since. The command and procedure are on the
  [truth checks page](collector-cutover-truth-checks.md#compare-against-a-baseline-captured-just-before-step-1).
- Record the identifiers the script needs: the collector kind, the external
  and in-tree collector instance IDs, the component ID and version, the
  component registry home the workloads use, the granted core fact kinds, and
  the Kubernetes names of the extension worker, the workflow coordinator, and
  the in-tree collector Deployments. Name every instance on both sides.
  `--external-instance` must list each activation the component runs (see
  `eshu component list`). `--in-tree-instance` must list every in-tree instance
  of the collector kind; the script treats any other instance as external. The
  documentation collector has no instance: use `--in-tree-direct`, change a source
  page first, and read [the direct producer page](collector-cutover-rollback-direct.md).
- Prepare the restore values: a Helm values overlay that re-enables the
  in-tree collector and its collector instance claims, and keeps
  `componentExtensionCollector.enabled` off. With that setting off the chart
  deletes the extension worker Deployment, and the script counts a missing
  worker Deployment as stopped. Commit the overlay with the cutover change so
  the rollback is reviewed ahead of time. In a GitOps environment, prepare the
  same change as a commit you can merge on demand.
- Set the database connection through the standard libpq environment variables
  or a password file. The script never takes a credential on its command line
  and never prints one.
- Check that `kubectl`, `helm` (for the Helm restore), `psql`, and `eshu` are on
  `PATH`. To run `eshu` inside a pod that mounts the component home, point
  `ROLLBACK_ESHU_BIN` at a wrapper script that runs `kubectl exec`. The same
  works for `ROLLBACK_KUBECTL_BIN`, `ROLLBACK_PSQL_BIN`, and `ROLLBACK_HELM_BIN`.
- Know the timeout knobs: `ROLLBACK_KUBECTL_REQUEST_TIMEOUT` (default `30s`,
  `0` disables) bounds each `kubectl` request, `PGCONNECT_TIMEOUT` (default
  `10` seconds) bounds each `psql` connection, and `ROLLBACK_CLOCK_SKEW_SECONDS`
  (default `30`) moves the replay window start back from the database clock,
  because the coordinator stamps work items with its own clock.

## The six steps and the primitive behind each

| Step | What happens | Existing primitive | Gate to continue |
| --- | --- | --- | --- |
| 1. Stop new claims | Remove the external activations, stop the extension worker, restart the coordinator. | `eshu component disable`, `eshu component list`, `kubectl scale`, `kubectl rollout restart` | The component has no enabled activation, no worker pod remains and the worker Deployment is at 0 replicas or absent, and the coordinator rollout finished. |
| 2. Drain leases | Wait until no external producer holds work. | The coordinator reaper (`ESHU_WORKFLOW_COORDINATOR_REAP_INTERVAL`) expires stale leases; the script only observes. | 0 claimed work items and 0 active claims for every instance of the kind outside the in-tree set. |
| 3. Revoke the grant | Revoke every producer grant for the external component. | `eshu component revoke-grant` | Every grant lists `revoked=true`. |
| 4. Restore the producer | Re-enable the in-tree collector and make the coordinator plan for it. | `helm upgrade --reuse-values` or a GitOps change, `kubectl scale`, coordinator restart | Steps 1 to 3 still hold when this step starts, and no claim overlap exists yet. |
| 5. Replay | Let the in-tree producer plan and finish work for its scopes. | The coordinator planning pass | No pending, claimed, or retryable item; at least one completed; none failed terminally. |
| 6. Verify | Check there is no dual authority and that fact truth equals the baseline. | Read-only SQL, then the read-truth queries on the [truth checks page](collector-cutover-truth-checks.md) | No dual authority and no difference from the baseline. |

Three details explain the shape of step 1:

- The coordinator and the extension worker read the component registry when
  they start. `eshu component disable` alone changes nothing for a running
  coordinator or worker. That is why step 1 also scales the worker to zero and
  restarts the coordinator.
- The script does not shorten or rewrite leases. A claim ends when its owner
  finishes it or when the coordinator reaper expires it after the lease TTL
  (`ESHU_WORKFLOW_COORDINATOR_CLAIM_LEASE_TTL`). Step 2 waits for that. Forcing
  a lease with raw SQL would bypass the fencing token that protects against a
  late write, so the script does not do it.
- The script does not trust the instance IDs you typed. `eshu component disable`
  reports "not enabled" for an instance that is already disabled and for an ID
  that does not exist. After the disables, step 1 reads `eshu component list` and
  refuses, before it scales or restarts anything, if the component still has an
  enabled activation. The drain and authority checks count the whole collector
  kind outside the in-tree set, so a mistyped `--external-instance` cannot hide a
  claim held by the real one.

## Activations (GitOps) mode

Some collectors run in *activations mode*: their authority lives in GitOps
values, not in a shared component registry. On these topologies the component
registry is a pod-local registry.json file on an `emptyDir` volume, re-seeded from
the `eshu-component-activations` ConfigMap by seed/reconcile init containers on
every pod start. `eshu component disable` and `eshu component revoke-grant` are
file-local writes the next pod start undoes there: running them scales the live
producer to zero and restarts the coordinator for a step that still ends
FAILED. Do not run them on this topology.

Pass `--activations-mode` for these collectors, with `--removal-commit` (the
GitOps commit that deleted the activation entry), `--gitops-repo` (a local
checkout holding that commit), and the mandatory
`--restore-applied-by-gitops`. The removal commit, merged and synced, REPLACES
script steps 1 and 3 with read-only proofs. Steps 2, 5, and 6 are unchanged.
(`verify` needs the proof options but not the restore flag; `verify --capture`
needs neither.)
Step 4 still scales the in-tree Deployment and waits for the rollout, but the
restore itself is a `git revert` of the removal commit plus a sync, never helm.

| Step | Durable store | Ephemeral / derived | Write (the act) | Read (the proof) |
| --- | --- | --- | --- | --- |
| 1G (replaces 1) | Git values file | ConfigMap, then pod-local registry.json | removal commit + sync | `git show` of the commit, live ConfigMap without the entry, `component list` absent or `activations=0`, worker absent or at 0 replicas, coordinator `rollout status` |
| 2 (kept) | Postgres claim tables | none | none, observe only | drain query: 0 claimed, 0 active |
| 3G (replaces 3) | Git values file (grant source) | pod-local grant rows | none: `revoke-grant` is NOT run | `component grants --producer`: zero rows, plus the removal-commit guard |
| 4 | Git revert commit; Postgres clock | rollout state | `git revert` + sync, scale, rollout waits | revert commit SHA, `rollout status` lines, DB clock as window start |
| 5 (kept) | Postgres work items / generations | none | none | replay query (or direct-commit signal): finished counts |
| 6 (kept) | Postgres facts + baseline file | none | none | truth equality + runbook read-truth queries |

Print the plan first. `plan` prints the GitOps sequence in full from the same
builders `run` executes: the `git show` read, the component list, the ConfigMap
read, and every workload and SQL line. Lines prefixed `operator$` are acts the
operator performs outside the script (merge the removal, sync the app, render
check, `git revert`); no step references a command the plan did not print.

```bash
scripts/collector-cutover-rollback.sh plan \
  --activations-mode \
  --removal-commit <removal-commit-sha> --gitops-repo <gitops-checkout> \
  --restore-applied-by-gitops \
  <the same collector, instance, component, grant, workload, and Deployment options>
```

Run it with the same options plus `--yes` and the baseline. Step 1G scales and
restarts nothing: the sync already rolled the workloads.

Three details explain the shape of the GitOps proofs:

- Zero grant rows prove removal only with both guards. A mistyped producer ID
  also reads zero rows, so step 3G additionally requires the component registry
  to be clear and the removal-commit diff to mention the activation. Name the
  producer exactly (the default is the component ID). One boundary stays
  operator-side: a producer typo combined with grant rows that linger after an
  otherwise complete removal still reads zero rows for the typo, so reconcile
  any surviving rows against the removal diff by hand.
- The ConfigMap check is a substring read and refuses fail-closed: an entry
  that shares text with the instance ID reads as "not synced". Name activation
  entries distinctly.
- The removal diff must mention every `--external-instance`. A commit that
  deletes an unrelated activation fails the proof instead of passing it.

This mode covers collectors with an in-tree producer to restore. A satellite
round-trip with no in-tree producer (the re-enabled activation is itself the
restored producer) keeps steps 1G through 3G as written and hand-runs the
replay and truth queries from the truth checks page against the re-enabled
activation, with the window re-anchored at the post-sync restart.

## Run it

Print the plan first. `plan` prints the six steps with the exact commands and
runs nothing.

```bash
scripts/collector-cutover-rollback.sh plan \
  --collector-kind <collector-kind> \
  --external-instance <external-instance-id> \
  --in-tree-instance <in-tree-instance-id> \
  --component-id <component-id> --component-version <component-version> \
  --component-home <component-home> \
  --grant-kind <granted-fact-kind> --grant-kind <another-granted-fact-kind> \
  --namespace <namespace> \
  --worker-deployment <extension-worker-deployment> \
  --coordinator-deployment <workflow-coordinator-deployment> \
  --in-tree-deployment <in-tree-collector-deployment> \
  --helm-release <release> --helm-chart <chart> \
  --restore-values <rollback-values-file>
```

Run it with the same options plus `--yes` and the baseline:

```bash
scripts/collector-cutover-rollback.sh run --yes \
  --baseline baseline-<collector-kind>.txt \
  <the same options as plan>
```

Each step prints its commands, a `RESULT` line, and an `EVIDENCE` line. Paste
every `EVIDENCE` line into the cutover record. A run ends with `ROLLBACK COMPLETE`.

Useful controls:

- `--through-step N` stops after step N. Use it in a GitOps environment: run
  `--through-step 3`, merge and sync the restore change, then resume with
  `--from-step 4 --restore-applied-by-gitops`. Replace the Helm options with
  `--restore-applied-by-gitops` for that resume. Applying the restore change
  before step 3 completes lets two producers claim at once. In activations
  mode the restore flag is mandatory from the start (see above), so there are
  no Helm options to replace.
- `--from-step N` resumes at step N and re-checks every earlier step against the
  live state first, so a resume cannot skip a gate. Step 5 also needs `--since`.
- `--drain-timeout`, `--step-timeout`, `--replay-timeout`: whole seconds (600, 180, 1800).
- `--keys-only` compares fact kind, count, and stable keys but not payloads.
- `--report-drift` makes a step 6 mismatch also print which stable keys were
  added, removed, or changed. It never accepts a difference; the exit code stays
  6. See the [truth checks page](collector-cutover-truth-checks.md#when-step-6-exits-6).

A partial run is safe to repeat, because every step re-checks the live state
before it acts. Rerun the same command from step 1, or resume at the step that
failed with `--from-step N` (after a step 5 timeout, add the `--since` value that
step 4 printed). A rerun does the following:

- An instance that is not enabled is reported and skipped. The registry check
  then decides whether the component is clear.
- A revoked grant is revoked again without error, and `helm upgrade` or a scale
  to the same state changes nothing.
- A worker Deployment that the restore overlay already deleted counts as
  stopped, so a rerun does not fail on `kubectl scale`. kubectl reports the same
  NotFound for a mistyped name, so only the pod selector check (it works while
  the worker pods carry the chart's default label) catches that.
- The coordinator restarts again, which is harmless: claims live in Postgres.

Run one copy of the script at a time. It takes no lock, so two runs interleave.

### Exit codes

| Exit | Meaning | What to do |
| --- | --- | --- |
| 0 | Done. | Record the evidence. |
| 2 | Usage error or missing `--yes` or baseline. | Fix the options. Nothing ran. |
| 3 | A step failed. | Read the `FAILED` line. Nothing after the failed command ran. Fix the cause and rerun. |
| 4 | Refused: a precondition is false. | Read the `REFUSED` line. It names the activation, claim, pod, Deployment, or grant that blocks the step. Do not work around it. |
| 5 | Timeout in step 2 or 5. | See the drain notes below, or the replay notes on the truth checks page. |
| 6 | Fact truth differs from the baseline. | See the comparison notes on the truth checks page. |
| 7 | Dual authority detected. | Stop. Both producers held authority for one scope. Treat it as an incident. The gate before the restore also raises it, which catches an early GitOps restore. |

### If the drain does not finish

Step 2 times out when claimed work remains after the limit. Do not continue and
do not restore the in-tree producer. Check, in order:

1. The coordinator is running. The reaper runs inside it.
2. `ESHU_WORKFLOW_COORDINATOR_REAP_INTERVAL` and the claim lease TTL are not
   longer than your drain timeout.
3. No extension worker pod for the external instance is still heartbeating.
   Step 1 waits for the pods that match `--worker-selector` to disappear and the
   Deployment to report 0 replicas. If your chart labels the worker pods
   differently, set that selector.

Then rerun. The script repeats step 1's checks and resumes the wait.

## Check authority, replay, and read truth

The script checks for dual authority and compares fact truth by itself. Three
things live on the companion page
[Collector cutover truth checks](collector-cutover-truth-checks.md): how to
confirm that no two producers hold authority, what "the last committed
generation" means per fact family and how to widen the replay window, and the
read-truth queries to compare before and after.

## What this runbook does not cover

- It does not remove the in-tree implementation. Removal waits for the cutover
  gate to pass, per the extraction policy.
- It does not roll forward. To move authority to the external producer again,
  follow the cutover procedure from its first step; a rollback leaves the
  extension worker stopped (scaled to zero, or deleted by the chart when the
  restore overlay keeps `componentExtensionCollector.enabled` off) and the
  grants revoked on purpose.
- Pending work items the external instance planned before step 1 stay in the
  work table and are never claimed, because nothing runs that instance. They do
  not affect read truth.
- Live rehearsal evidence belongs in the cutover record. The script was tested
  against fakes and a throwaway Postgres, not a deployed environment.

## Related

- [QA drill window](qa-drill-window.md)
- [Collector cutover truth checks](collector-cutover-truth-checks.md)
- [Collector Repository Migration Policy](../gates/collector-extraction-policy.md)
- [Component producer grants](../../public/reference/plugin-trust-model.md#component-producer-grants)
- [Component package manager](../../public/reference/component-package-manager.md)
- [Hosted extension operator policy](../../public/extend/index.md#hosted-extension-operator-policy)
- [HTTP API reference](../../public/reference/http-api.md)
