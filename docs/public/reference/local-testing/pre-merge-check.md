# Pre-Merge Check

`scripts/dev/pre-enqueue-check.sh` is a read-only check that fails closed.
Maintainers run it immediately before approving a merge. It was written for the
merge-queue enqueue step. `main` has had no merge queue since 2026-10-16, so
the `merge-queue` arm reads an absent queue and passes with `queue empty`. This
page is named for the script's real job, verifying a PR before merge, while the
script keeps its file name and its queue arm until maintainers decide to drop
or restore them. It re-derives the facts a reviewer used to collect by hand, so
reviewers inspect one report instead of re-running each query.

```bash
GH_TOKEN="$(gh auth token --user <account>)" \
  scripts/dev/pre-enqueue-check.sh <pr-number> <expected-head-sha>
```

`<expected-head-sha>` is the full 40-character SHA that passed review. The
script uses the ambient `gh` authentication. On a machine where the active
`gh` account cannot read the repository, prefix `GH_TOKEN` as shown above.
`PRE_ENQUEUE_REPO=owner/name` overrides the repository slug from `gh repo view`, and
`PRE_ENQUEUE_REMOTE` overrides the git remote (default `origin`). The script reads
the ruleset-required contexts by running `go -C go run ./internal/devcmd/ci-gates contexts`,
so it needs Go on `PATH`. `PRE_ENQUEUE_CI_GATES` replaces that command and
`PRE_ENQUEUE_REGISTRY` the registry path. The script splits
`PRE_ENQUEUE_CI_GATES` on whitespace and honors no quoting, so a path or
argument with a space becomes separate words. That usually fails with exit `2`,
but if the first word is itself a command, that command runs with the rest as
arguments. Point the variable at a wrapper script instead.
If `ci-gates` cannot list a ruleset
context, the script exits `2` rather than guess. `ESHU_REVIEWD_AUTHORS`
overrides the comma-separated GitHub logins trusted to post `reviewd` verdict
markers (defaults to the maintainer account plus `reviewd[bot],eshu-reviewd[bot]`). Pass
`--dispositioned <context>=<issue-or-reason>` before the two positionals ONLY to
accept a superseded-red attempt of a non-ruleset, non-`reviewd` check whose
latest attempt on HEAD is green (see the `checks` arm); latest-attempt reds,
`reviewd`, and ruleset-required checks can never be dispositioned.

## Arms

Each arm prints one `PASS` or `FAIL` line. Any `FAIL` exits `1`, and a usage
error or a missing tool, including a missing publish skill install, exits `2`.

| Arm | Passes when |
| --- | --- |
| `pr-state` | The PR is `OPEN`, not a draft, and `headRefOid` equals the expected SHA. |
| `merge-main` | `git merge-tree --write-tree origin/main <head>` is clean after fetching `main` and the head. The arm also prints a base-drift note: how many commits `main` is past the branch's merge base, and which files both `main` and the PR changed since that base. A clean merge can still need a regenerated artifact, such as `ci-gates.md`, rebuilt, so reviewers read this note. It fails only when there is no merge base. |
| `merge-queue` | The head merges cleanly with the merge-queue tip: the `headCommit` of the last queued entry that is not this PR. A queue entry's `headCommit` is the GitHub-built merge-group commit, not the PR's own head, and it contains `main` plus every PR up to that entry. For example, #7311's entry `26a514a55` has parent `main` `98394122f`, while that PR's head was `f9992c17f`. Checking against the tip therefore covers the whole queue, so a collision that a check against `origin/main` alone misses still fails here. The arm prints the file overlap with each queued PR. An empty queue, or no queue at all as on `main` today, passes with `queue empty`. |
| `checks` | The merge rule holds on the head's check runs and commit statuses, read with `gh api repos/<owner>/<repo>/commits/<sha>/check-runs` (REST, paginated) and `gh api repos/<owner>/<repo>/commits/<sha>/status`. Every context that `ci-gates contexts --ruleset-only` lists (`go-core-complete`, `go-race-complete`, and `reviewd`) must be `success`, as a check run or, failing that, a commit status; the set comes from `specs/ci-gates.v1.yaml`, never from a list in the script. Absent, `pending`, `expected`, `failure`, or `error` on a ruleset-required context fails, and any `pending`/`expected` `reviewd` or `reviewd/*` commit status always blocks regardless of manifest membership. A non-required check — a skipped leaf such as `call-bench` on a docs-only head — never blocks while pending or absent: the arm prints a note. (The deleted `required-gates-complete` aggregate has no publisher.) Any latest-attempt completed red check run (`failure`, `cancelled`, `timed_out`, `action_required`), unclassified conclusion, or `failure`/`error` commit status ALWAYS fails and cannot be waived with `--dispositioned` — failing GHA checks must be fixed even when not caused by the PR. A run is judged by its `status` and `conclusion`, never by its name (`success`, `skipped`, and `neutral` pass). The default `filter=latest` read returns the latest run per name within each check suite; every suite's rows count except for manifest contexts, where the newest suite wins and superseded suites are noted. Zero rows or a `gh api` error fails closed. A second paginated `filter=all` read compares check run IDs to surface superseded attempts that completed `failure`, `timed_out`, or `action_required` even after a green rerun (`superseded-red=N: <check> (check run <id>, <conclusion>, <completed_at>)`; superseded `cancelled` or green attempts are ignored). `--dispositioned <check>=<issue-or-reason>` splits at the first `=`, repeats per check, and applies ONLY to a `superseded-red` attempt of a non-ruleset, non-`reviewd` check whose latest attempt on HEAD is green (with a linked root-cause/flake issue). Uses on `reviewd`, ruleset-required checks, or any currently red check are printed as `ignored` and never waive a failure. `mergeStateStatus` must be `CLEAN` (so `UNSTABLE` always fails); a PR already in a merge queue (`IN-GROUP`) accepts `UNKNOWN` or `CLEAN`. |
| `threads` | GraphQL `reviewThreads` has zero unresolved threads (a truncated page fails closed, matching `required_review_thread_resolution: true` on `main`), AND the latest non-dismissed `reviewd` review on HEAD from an authorized author (`ESHU_REVIEWD_AUTHORS`, defaults to the maintainer account plus `reviewd[bot],eshu-reviewd[bot]`) is not blocking. Body-only P0/P1 or missing-proof `reviewd` verdicts fail even when inline threads are 0; forged clean markers from any other author are ignored. |
| `body` | The body contains either a bare `#N` issue reference (including `Issue: #N`) or `Closes`/`Fixes`/`Resolves #N`, and no AI attribution as the `no-ai-attribution` gate defines it. The report labels closing keywords so the caller can confirm each issue is meant to close; it labels a bare reference as non-closing and does not infer issue closure. When both forms occur, it lists both categories separately. That definition, a shared pattern in `scripts/lib/ai-attribution-pattern.sh`, matches an AI-tool co-author trailer, a "generated with" line that names an AI tool, the robot-emoji footer, or the vendor noreply address. Prose that only describes attribution, and a human co-author trailer, both pass. The same arm fails a body that carries an environment or organization identifier, as the `no-private-identifiers` gate defines it (the shared pattern in `scripts/lib/private-identifier-pattern.sh`); the report names the body line numbers and never repeats the matched text. |
| `shape` | The publish skill's `check-shape.sh --pr` prints no `FAIL` line on the body (#12129). The skill is installed by the eshu-agent-kit, not committed: the script looks in `.claude/skills/eshu-publish`, `.codex/skills/eshu-publish`, `.agents/skills/eshu-publish` and `.agents/skills/publish` of this checkout and of the main checkout a linked worktree shares. `PRE_ENQUEUE_CHECK_SHAPE` names a `check-shape.sh` explicitly. A missing install exits `2` and names the installer, so a skipped check can never read as a clean body. A non-zero exit with no `FAIL` line also fails. |
| `closing` | No closing keyword is undeclared (#12129). GitHub closes an issue on `close`, `closes`, `closed`, `fix`, `fixes`, `fixed`, `resolve`, `resolves` or `resolved` followed by an issue reference, in any case, with an optional colon, in the PR description or a commit message ([GitHub docs](https://docs.github.com/en/issues/tracking-your-work-with-issues/using-issues/linking-a-pull-request-to-an-issue)). It also reads a parenthesis between the two, so on PR #7679 GitHub listed #7212 in `closingIssuesReferences` for a commit subject ending `resolved (#7212)` (the issue was closed by hand later, so that list shows a link, not a close), and it ignores negation, so "does not close #7212" is read as a closing reference too. The arm scans the PR title, the PR body and every commit message in `origin/main..<head>` (the commits a merge of `main` brings in are already on `main`, cannot be reworded and are not PR commits to GitHub, so they are left out; commits from other branches merged into the PR are read) with a slightly wider pattern (colons, spaces and `(` between keyword and reference; `#N`, `GH-N` and `owner/repo#N`) and fails on any reference that line 1 of the body does not declare. The declaration is a first line that starts with a closing keyword, such as `Fixes #N.`, which the publish skill already requires as the opening line. It declares that issue only. `Refs #N` never closes. A cross-repo close cannot be declared, because `check-shape.sh` rejects `Fixes owner/repo#N` on line 1, so it fails closed. With no merge base the arm prints a note instead of a second `FAIL`, because `merge-main` already failed. |

The `checks` arm uses `gh api`, not `gh pr checks --json`, because `gh` 2.46.0
has no `--json` flag on `gh pr checks`. The REST read needs no newer `gh`.

The script performs one read. It does not replace the two-consecutive-stable-reads
rule for CI completion. Run it only after the caller's watcher has seen the full
check set stable twice.

The script writes nothing to GitHub and never touches a branch, the index, or
the worktree. `git fetch origin main` advances the remote-tracking ref
`origin/main`. The head and queue-tip commits are fetched by SHA, which stores
objects only, and `git merge-tree --write-tree` writes loose objects only.

## Self-test

```bash
bash scripts/dev/test-pre-enqueue-check.sh
```

The self-test is hermetic. A fake `gh` on `PATH`
(`scripts/lib/test-pre-enqueue-check-fake-gh.sh`) serves JSON for each case and
rejects `gh pr checks --json` as `gh` 2.46.0 does. A fake `ci-gates`
(`scripts/lib/test-pre-enqueue-check-fake-ci-gates.sh`) serves the per-case
ruleset and manifest context lists, and one case runs the real
`go run ./internal/devcmd/ci-gates` against `specs/ci-gates.v1.yaml`. The `shape` and `closing` cases live in `scripts/lib/test-pre-enqueue-check-body-cases.sh`. The kit is not installed in the CI job that runs the self-test, so a fake `check-shape.sh` (`scripts/lib/test-pre-enqueue-check-fake-check-shape.sh`, set through `PRE_ENQUEUE_CHECK_SHAPE`) speaks the real contract; `PRE_ENQUEUE_REAL_CHECK_SHAPE=<path>` also runs two cases through the real script. The checks-arm cases live in
`scripts/lib/test-pre-enqueue-check-checks-cases.sh` and the `reviewd` handshake
cases in `scripts/lib/test-pre-enqueue-check-reviewd-cases.sh`. The
superseded-attempt cases (attempt 1 red, attempt 2 green, the disposition, the
single-attempt pass, and a failing `filter=all` read) live in
`scripts/lib/test-pre-enqueue-check-attempts-cases.sh`; the fake `gh` serves their second read from `check-runs-all.json`. A local bare repository stands in for `origin`, so the merge-tree arms run real
merges over real conflicts. One all-green case must exit `0`. Each arm has a
seeded RED that must exit `1` with a single `FAIL` line naming that arm. The
registry row is `pre-enqueue-check` in `specs/ci-gates.v1.yaml`, and CI runs the
self-test in the `Verify ci-gate registry test mirror` job.
