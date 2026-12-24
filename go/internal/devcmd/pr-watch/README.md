# pr-watch

One committed watcher for the pull requests a session owns (#9095, part of
#9092). It replaces the hand-rolled poll loops that missed review threads,
trusted a single zero-pending read, ran under the wrong account, or exited
silently.

```bash
cd go && go run ./internal/devcmd/pr-watch -dir .. -account <gh-login> 9101 9102   # foreground
```

Run the built binary in the background under the harness Monitor so each
output line wakes the agent:

```bash
cd go && go build -o /tmp/pr-watch ./internal/devcmd/pr-watch
ESHU_PR_WATCH_ACCOUNT=<gh-login> /tmp/pr-watch -dir /path/to/worktree 9101 9102   # -dir must be the repo root
```

Events, flags, and account rules are in `doc.go`. In short:

| Event | Meaning | What to do |
|---|---|---|
| `CI-FAIL` | A check ended red; the line carries the job and log tail | Reproduce the failing gate, fix, push |
| `CONFLICT` | `CONFLICTING`, `BEHIND`, or persistent `UNKNOWN`, with a test merge | `recipe=4a`, `count-choice-lines`, `rebase`, or `unknown`; see below |
| `NEW-THREAD` / `NEW-REVIEW` / `NEW-COMMENT` | Feedback from any author | Fix first, then reply and resolve |
| `HEAD-MOVED` | The head SHA changed | `source=foreign` means someone else pushed: fetch before you push |
| `MERGED` / `CLOSED` | The PR ended | Stop pushing to the branch |
| `GREEN` | Rollup SUCCESS, nothing pending, every check read, every merge-rule context present and successful, head and total unchanged on two reads | Judge threads and the merge bar; GREEN is not "mergeable" |

## Conflict recipes

The labels follow [conflict-recipes.md](../../../../.agents/skills/eshu-code-review/references/conflict-recipes.md)
and [Row 4a](../../../../.agents/skills/eshu-code-review/SKILL.md#row-4a-mechanical-conflict)
in `eshu-code-review`. The watcher only names files; it never counts choice
lines.

- **`4a`.** Every conflicted file is a recipe file: `CHANGELOG.md`,
  `go/internal/collector/repo/git/testdata/content_version_pin.json` (and
  `snapshot_freshness.go`, whose constant the same recipe re-pins),
  `specs/live-postgres-readiness-weights.v1.json`, or a path in the `GENERATED`
  list of `scripts/verify-live-postgres-readiness-drift.sh` (read from the
  checkout). Follow the recipe and run its named check; row 4a holds at any size.
- **`count-choice-lines`.** At least one conflicted file is not a recipe file.
  Row 4a may still apply at 10 or fewer choice lines in 2 or fewer files; more
  than that is row 4b. `surface-inventory.generated.json` is not a recipe file.
  If `agent_rule_files=N` is present, run `bash scripts/verify-docs-contradiction.sh`.
- **`rebase`.** The test merge was clean, usually `BEHIND`. Rebase onto the base
  and follow `rebase-verify.md`.
- **`unknown`.** The test merge could not run (see `reason=`); read the
  conflict yourself.

## What GREEN means

`GREEN` needs all of: rollup state `SUCCESS`; no pending check; every check read
(nodes equal the rollup total); every merge-rule context present and `SUCCESS`;
and the same head and total on two consecutive polls. The merge-rule contexts
come from `go -C go run ./internal/devcmd/ci-gates contexts --registry ../specs/ci-gates.v1.yaml --ruleset-only`
(today `go-core-complete` and `go-race-complete`), run once at start from `-dir`,
which must be the repository root. If that read fails or returns nothing, the
watcher exits with a `WATCH state=exit` line. `-required a,b` overrides it.
The list is read once at start, so restart the watcher if the registry's ruleset
contexts change.

Why the contexts matter: a fresh PR sits with only its always-on external checks
(about five, all green) for minutes before the Actions wave registers, and two
stable reads of that set would otherwise read as done.

GREEN does not prove the PR is mergeable or that threads are resolved (the line
prints `merge=` and `unresolved=`). It does not need to prove "no red": any
completed red check, required or not, is already a `CI-FAIL` event.

## Cost and noise

Each poll costs one GraphQL call per PR (about one point). A set above 100
checks (live PRs run 120 to 130) adds a lean follow-up page per extra 100, which
reads only checks and the head SHA. `BEHIND` fires again each time the base
advances, because the event key includes the base SHA; each time costs one
fetch, one `merge-tree`, and one line. Every child process has a deadline, a timed-out call is killed with its whole
process group, and git never prompts. Branch names and SHAs from GitHub are validated before they
reach git.

## Design notes

- State is read on every poll; the watcher keeps only markers of what it
  already reported. Nothing about a PR is cached at launch.
- The account comes from `-account` or `ESHU_PR_WATCH_ACCOUNT`, not "the active
  gh user": the shared keyring holds more than one login, and a token for the
  wrong one reads as a 404.
- Logs come from `gh api --allow-escape-sequences repos/O/R/actions/jobs/ID/logs`
  because `gh run view --log-failed` refuses while a run is in progress.
- The tests run the real `run` and real `os/exec` path against a fake `gh`
  (the test binary re-executed) and a real git repository with a real conflict.
