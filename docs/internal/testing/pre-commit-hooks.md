# Pre-commit Hooks

Local [pre-commit](https://pre-commit.com) hooks mirror the CI gates that most
often block PRs, so they fail fast at commit time instead of after a push. The
goal is simple: a PR that passes the hooks should not be bounced by these gates
on GitHub.

## Setup

One idempotent command, safe to re-run from any worktree:

```bash
pip install pre-commit            # or: brew install pre-commit
scripts/dev/bootstrap-hooks.sh    # installs commit + pre-push + commit-msg hooks
```

`bootstrap-hooks.sh` wraps the `pre-commit install` invocations below. Worktrees
share the clone's `.git/hooks`, so running it once per clone covers every
worktree. Equivalent manual form:

```bash
pre-commit install --install-hooks         # commit-stage hooks
pre-commit install --hook-type pre-push    # gosec / telemetry / e2e run at push time
pre-commit install --hook-type commit-msg  # AI-attribution check on the message
```

Git cannot run hooks on a fresh clone without this one install step, and any
hook is bypassable with `--no-verify`. The non-bypassable enforcement is CI.

The Go hooks bootstrap `golangci-lint` and `gosec` at the **exact versions CI
uses**, built with the repo's local `go` toolchain, on first run (cached under
`.git/eshu-precommit`). This is deliberate: do **not** rely on a brew/system
`golangci-lint` — the custom file-length plugin must be built with the same Go
build as the host binary, and a mismatched toolchain fails `plugin.Open`.

## What runs

| Hook | Stage | Mirrors CI gate |
| --- | --- | --- |
| `agent-canon` | commit | `.github/workflows/contracts.yml` — AGENTS.md is the only agent canon, stays below 500 lines and within its byte cap; any CLAUDE.md is refused |
| `agent-text-regrowth` | commit | `.github/workflows/contracts.yml` — no AGENTS.md below the repository root and no `docs/internal` agent-process page is tracked |
| `no-ai-attribution-content` | commit | `.github/workflows/contracts.yml` — no AI-attribution markers in staged content |
| `no-ai-attribution-message` | commit-msg | `.github/workflows/contracts.yml` — no AI-attribution markers in the commit message |
| `no-private-identifiers-content` | commit | `.github/workflows/contracts.yml` — no environment or organization identifier in staged added lines |
| `no-private-identifiers-message` | commit-msg | `.github/workflows/contracts.yml` — no environment or organization identifier in the commit message |
| trailing-whitespace, end-of-file-fixer, merge-conflict, check-yaml | commit | `git diff --check`, basic hygiene |
| check-added-large-files (≤1 MB) | commit | catches a stray committed Go build artifact |
| `go-fmt` (`golangci-lint fmt --diff`) | commit | the gofumpt formatting gate |
| `go-lint` (`golangci-lint run`) | commit | the `Lint Go` gate (errcheck, staticcheck, …) |
| `go-file-cap` | commit | the 800-line production Go file cap (`_test.go` exempt; the `filelength` plugin) |
| `no-ephemeral-docs` | commit | `scripts/verify/no-ephemeral-docs.sh` — blocks new ephemeral evidence, review, and plan files (including `go/**/evidence-*.md`) and newly added PR evidence markers in `go/**/*.md` |
| `go-package-docs` | commit | `scripts/verify/package-docs.sh` (new packages need doc.go/README.md) |
| `capability-surface-inventory` | commit | the `surface_stale` drift gate (run the generator after catalog/command changes) |
| `review-attest-pre-push` | **push** | an agent push needs a matching review receipt; a human push passes automatically with a logged line and requires no key, trailer, or receipt ([details below](#review-receipt-on-agent-pushes)). CI runs the hook's hermetic self-test mirror (`contracts.yml`, `Verify ci-gate registry test mirror`); per-push receipt enforcement is local-only. |
| `naming-glue-gate` | **manual** (opt-in) | model-judged glued-compound directory names (`naming.md` rule 3). It calls the DeepSeek API, so it needs a key, and it fails open without one. CI does not re-run it. |
| `agent-doc-refs` | **manual** (opt-in) | `contracts.yml` (`Agent hygiene gate`) — every path and Go test named in `AGENTS.md` and `docs/internal/` resolves (`scripts/verify/agent-doc-refs.py`). Also a `make pre-push` floor gate. |
| `go-dir-gate` | **manual** (opt-in) | `test.yml` / `dirgate` — Go directory-size and sibling-package naming gate (`scripts/verify/dirgate.sh`). Also a `make pre-push` floor gate. |
| `go-gosec` | **push** | the gosec security gate on the changed packages. Also in `make pre-push` as `gosec-changed` (#8326), so it runs twice per push (0.3-8 s for changed packages; a change to a trigger file such as `go/go.mod` scans the whole module, 40-85 s). Fails closed (#8335): a non-zero gosec exit (143 is SIGTERM), a missing, empty or unparsable result, zero files scanned, a scanned file count that differs from `go list`, or a package with Go errors fails the run. |
| `go-telemetry-coverage` | **push** | the telemetry-coverage gate (a new metric or pipeline stage must be reflected in `docs/internal/observability/telemetry-coverage.md`, and the doc must not drift from `instruments.go`). Diffs the branch against origin/main. |
| `docs-build-changed` | **push** | the docs build (`mkdocs build --strict` on changed docs/navigation/project-guidance files). Bounded by `ESHU_DOCS_BUILD_TIMEOUT_SECONDS` (default 600); fails closed past the bound (#7983). |
| `go-test-changed` | **push** | changed-package `go vet` + `go test -count=1` (`scripts/dev/prepush-go-test.sh`). Catches edits made after the last passing test run; skips duplicate Go test execution when the exact clean committed tree already passed `make verify` or `make pre-push` (dirty trees are not stamped; logged bypass documented in script header). |

The lint/format/gosec hooks run only on the **changed packages**, so a normal
commit is fast. Since #12384 the lint hooks run the full config: the custom
`filelength` and `eshu` plugins are built once per plugin-source change and
cached (keyed by plugin sources + golangci-lint version) under the shared
tool cache, so local lint executes the same analyzers as CI; only the format
hooks use a plugin-stripped config copy.

## Notes

- The commit-stage gates are fast — do **not** `git commit --no-verify`. The
  slow gates (gosec, telemetry) run at **push**. A person may skip
  local push hooks with `git push --no-verify`; an agent never does, and it
  never skips the receipt check described in [Review receipt on agent
  pushes](#review-receipt-on-agent-pushes). Only the owner can grant a skip
  after seeing the hook's output. Either way CI re-checks every gate and is the
  non-bypassable source of truth.
- Versions track CI automatically: the wrapper reads the `golangci-lint` and
  `gosec` pins from `.github/workflows/test.yml` and `security-scan.yml`.
- The `no-private-identifiers` hooks scan added lines and commit messages only,
  so a file that already names an environment needs no exception. The script
  header of `scripts/verify/no-private-identifiers.sh` documents an optional
  local deny-list file for identifiers that cannot be listed in a public
  repository, and CI never sets it. No match prints its text: a hit in added
  content prints as file and line, and a hit in a commit message as
  `commit-message line N`.
- Implementation: `scripts/dev/precommit-go.sh` and `.pre-commit-config.yaml`.

## Opt-in manual hooks

Three hooks sit in the `manual` stage of `.pre-commit-config.yaml`, so
`pre-commit install` never runs them during a normal commit or push.
`naming-glue-gate` needs a DeepSeek API key, `agent-doc-refs` checks
`AGENTS.md` and `docs/internal/` citations, and `go-dir-gate` checks Go
directory-size and sibling-package naming rules.

`review-attest-pre-push` stays on the `pre-push` stage because it classifies
pushes by process ancestry: human terminal pushes pass automatically with no
API key, trailer, or receipt (even when `go` is not on `PATH`), while
agent-harness pushes require a matching review receipt. CI re-runs
`agent-doc-refs` in `contracts.yml` (`Agent hygiene gate`) and `go-dir-gate` in
`test.yml` (`dirgate`), and the `make pre-push` floor runs both locally;
`naming-glue-gate` is local/manual-only, and per-push receipt enforcement runs
locally in the `pre-push` hook while CI runs its hermetic self-test mirror.

Run the manual hooks on demand:

```bash
pre-commit run --hook-stage manual naming-glue-gate
pre-commit run --hook-stage manual agent-doc-refs --all-files
pre-commit run --hook-stage manual go-dir-gate --all-files
```

## Review receipt on agent pushes

`review-attest-pre-push` (`scripts/dev/pre-push-review-attest.sh`, which runs
`ci-gates review-attest pre-push`) decides each push in this order:

1. **Who pushes.** The hook walks the process ancestry. If any ancestor is an
   agent harness executable (`claude`, `codex`, `muse`, `opencode`, `gemini`,
   `agy` or `cursor-agent`, matched by exact basename), it is an agent push.
   Environment markers such as `CLAUDECODE` are recorded as evidence only: a
   terminal started from inside an agent session inherits them, so they cannot
   tell the owner from the agent. A marker with no agent ancestor is a human
   push with a warning. If `ps` fails, the push is refused.
2. **A human push** prints `review-attest: human push (no agent ancestor);
   receipt not required` and passes. No ref rules apply.
3. **An agent push** may delete a branch other than `main` or `master`. It may
   not push to or delete `main` or `master`, move or delete a tag, or touch any
   ref outside `refs/heads/` and `refs/tags/`. A tag push can start the publish
   workflows, so an agent may create a tag only when its commit (an annotated
   tag is peeled) is already on `origin/main`, which went through review and CI;
   that passes as lane `merged-tag`. Run `git fetch origin main` first if the
   commit just merged. A human tag push passes. A branch push must send the checked-out commit to
   `refs/heads/<current branch>`. Every ref of the push is checked before an
   owner order is spent, so one refused ref spends no token.
4. **The receipt.** `review-attest verify` runs with the default paths. A
   matching receipt passes (`lane=receipt`).
5. **A receipt-less lane.** With a stale or missing receipt the hook still passes
   a push it can prove, from git objects, belongs to an exempt lane. Every lane
   measures from the anchor, the last receipted review, so limits are cumulative.
   With no anchor there is no lane.
6. **An owner order.** One unspent owner-order token passes one push.
7. **Refusal.** The hook prints each lane's first failing criterion, the
   expected receipt path, and the capture command.

| Lane | Passes when |
|---|---|
| `tier-s` | the branch only grew since the anchor, within 5 files, 60 changed lines and 20 net-new Markdown lines; every file is Markdown, shell, JSON, YAML, a test or a fixture; none is a gate, hook or agent-rule path or a path that a gate definition, a workflow or a `.pre-commit-config.yaml` hook entry names; none is under `.github/`, `go/tools/internal/review/`, `go/tools/internal/devcmd/ci-gates/`, `go/tools/internal/cigates/`, or is one of the hook scripts; a test, fixture or golden file that already exists may only gain lines after its last line (no deleted, changed or inserted line); no added line disables a test (`t.Skip`, `// +build`, `os.Exit(`, `TestMain(`, `testing.Short`, `test.run`, `test.skip`, `os.Args` in a Go test, a bare `return` in a test file, `exit 0` or `return 0` in a test script, `\|\| true`, and similar) |
| `rebase-identical` | history was rewritten and each anchor commit replays onto `origin/main` to exactly the tree the branch holds |
| `row-4a` | a rebase with up to 2 conflicted tier S files and at most 10 choice lines |
| `conflict-fix` | a rebase with one conflicted file of any type (not a gate or agent-rule path) and at most 10 choice lines |

The numbers and path lists live in `specs/review-lanes.v1.yaml`; the hook reads
that file from the anchor commit, never from the worktree. A pass prints and logs
`unenforced: open-findings,claims,checks,pr-comment`: the hook does not read
GitHub, so those four criteria stay the reviewer's job.

An **owner order** is a prompt line that begins `push it`, with no negation
(`don't`, `do not`, `not yet`, `wait`) and no `?`. The eshu-agent-kit prompt hook
turns it into a token bound to that session's harness process. It covers one push
for 60 minutes. "Go ahead" and "ship it" mint nothing. Where a harness has no
prompt hook, the owner runs this in their own terminal:

```bash
go -C go/tools run ./internal/devcmd/ci-gates review-attest owner-order --branch <branch> --note "push it"
```

The command refuses when it has an agent ancestor. Tokens live in
`<git-common-dir>/eshu-review/owner-orders/` and move to `used/` when spent; a
symlink anywhere on that path is refused, and a harness nested under another
harness cannot spend a prompt token.

**When the Go hook cannot be built.** The adapter builds `ci-gates` from the
checkout in two stages. Stage 1 is offline (`GOPROXY=off`, fixed in the script),
so a cold toolchain or module cache fails in milliseconds instead of waiting on a
network. If it builds, Go decides the push. If it fails, a shell ancestry walk
(`scripts/lib/common/review-attest-fallback.sh`, reading the same basename list as Go,
`go/tools/internal/review/attestation/agent-executables.txt`) classifies the push:

| Walk result | What happens |
|---|---|
| no agent ancestor | prints `review-attest: human push (no agent ancestor; hook binary unavailable: <stage 1 cause>); receipt not required`, appends a log line and passes; no network call |
| an agent ancestor | stage 2 runs a normal networked build with your own Go settings and no timer; if it builds, Go decides, receipt rules included; if not, the push is refused with the build error |
| a process table it cannot read (ps error, a loop, more than 64 levels) | refused and logged as class `unknown` |

An agent push on a dead network can wait on Go's own dial timeout (about 30 s)
in stage 2 before it is refused. No variable or flag picks the stage or bypasses
the agent class; the hook test's force-agent override can only force the agent
class, never the human class (see `go/tools/internal/review/attestation/README.md`).

Every decision appends one JSON line to
`<git-common-dir>/eshu-review/push-log.jsonl` (time, class, signal, branch, sha,
remote name, ref, lane, result, reason, and for lane decisions the anchor head,
counts and the unenforced list). A push the owner types into an agent
harness counts as an agent push; push from your own terminal.

NOT_COVERED:

- A lane cannot prove a conflict resolution that regenerates a file, a conflict
  larger than the caps, or an agent-rule conflict with choices; those take a
  scoped review and a receipt, or an owner order.
- A branch whose anchor commit lacks `specs/review-lanes.v1.yaml` has no lanes
  until a review is captured on a commit that carries it.
- Owner-order tokens are plain JSON files in
  `<git-common-dir>/eshu-review/owner-orders/` (writable by the same local UID
  as the agent). The terminal mint refuses agent callers on the CLI path and
  tokens are one-spend via atomic rename, but a process with git-dir write
  access can create a token file directly without calling the mint or the kit
  prompt hook (the same local trust boundary as a self-captured receipt or
  `git update-ref`), and a detached pane running the mint has no agent
  ancestor. Every `lane=owner-order` pass is logged to `push-log.jsonl` with
  `token_id`, `token_kind`, and `reason` alongside `class=human` pushes so the
  owner can audit spends against actual authorizations; CI remains the
  non-bypassable gate.
- Under pre-commit, the tag rule covers only a tag push on a commit the remote
  lacks. pre-commit runs no hook for a tag on a commit the remote already has or
  for any tag delete, so an agent tag on an unmerged commit the remote already
  holds, or a tag delete, is not refused by this hook. A release tag on a main
  commit is in that set and would pass anyway. Nothing on GitHub blocks a tag publish today: there is no tag ruleset and
  no approval step before the publish workflows run (tracked in
  [#12181](https://github.com/eshu-hq/eshu/issues/12181)). The main and master
  delete refusal has the same gap: it holds only for the native git hook, because
  pre-commit skips deletes.
- pre-commit hands a pre-push hook only the first ref of a push that is not a
  delete and has commits the remote lacks. A push of several refs is checked for
  one ref under pre-commit. The Go command checks every line it is given.
- An agent that starts the push outside its own process tree (a detached
  terminal pane, `launchctl`, `at`) is classified human. The log shows it as a
  human push at a time the owner did not push. CI stays the gate nobody can skip.
- Only `claude` is verified live. The other basenames come from the harness
  names and are unchecked against a running harness; a harness that runs as
  `node` or `bun` does not match.
- A clone without pre-commit installed has no local hook, like every hook here.

## Push stalls and bounds

The pre-push hook does not defer to an already-run `make pre-push`: the floor
diffs the committed HEAD against the base, while the hook evaluates the pushed
refs, so a green floor never implies a passing push. Keep both; the
non-bypassable enforcement stays CI.

Two checks run in both. Changed-package gosec (0.3-8 s wall; 40-85 s when a
trigger file forces the whole module) and the docs build (0-18 s) are in the
floor so a finding fails before the review receipt, and they run again here on
the push. The repeat is the price of keeping no stamp. `gosec-changed` diffs against the
merge-base with `origin/main` (the same base override the floor honors), also scans staged
and unstaged work, and scans the whole module when `go.mod`, `go.sum`, the
gosec scripts or `security-scan.yml` change. An unresolvable base exits 2.

gosec v2.27.1 used to skip its SSA analyzers (G115, G118, G405, G406, G407,
G602) on `internal/storage/postgres` without saying so (#8339): it passed one
`go/packages` pattern per file, and `go/packages` splits a pattern list over
16,383 bytes into several `go list` runs and keeps only the first run's imports.
A short symlink alias stretched the budget until the package outgrew that too
(#11241). The pinned gosec is now `v2.31.0`, the first release that loads
module packages by directory (securego/gosec#1803 and #1806, #11243), so no
package has a per-file pattern budget and the alias is gone. Older tags
predate those commits and are not usable. The arm passes every package as an explicit directory,
never `./...`. It still refuses a run whose scanned file count differs from the
`go list` file count, any Go error, and a run outside the module root. The
version extractor in `precommit-go.sh` reads the whole version token from
`security-scan.yml`. CI runs the same whole-module arm after its SARIF upload,
so findings reach the Security tab before the arm can fail the job.

The gosec gate covers production code only. It runs gosec without `-tests`, by
design, so `_test.go` files never reach the gate or the Security tab (#8341).
To look at test code, run the pinned `golangci-lint` with `linters.default: none`
and only `gosec` enabled, the rules you want under `settings.gosec.includes`,
severity and confidence `low`, `run.tests: true`, and both
`issues.max-issues-per-linter: 0` and `issues.max-same-issues: 0`, because
golangci-lint otherwise truncates the list. A tests-on scan of
`internal/storage/postgres` found sixteen G115 and G602 findings; they are
fixed, so that package now scans clean.

A push that prints nothing for minutes is a slow hook under host contention,
not a mutex wait. Pre-commit captures a passing hook's output until the hook
exits, and the hook path never waits on the live-gate mutex: a push finished
in 35 seconds with the lock held throughout (#7983 shim, 2026-10-12).

The docs-build hook is bounded by `ESHU_DOCS_BUILD_TIMEOUT_SECONDS`
(default 600; the full strict build measures about 11 seconds warm on the
shared host). Past the bound it fails closed: it names the live-gate holder
(pid and worktree) when one is held, prints host load, and exits non-zero, so
the push stays blocked but loudly. Raise the bound for one push by exporting
`ESHU_DOCS_BUILD_TIMEOUT_SECONDS` in the environment that runs the push.

Bypassing the hooks (`core.hooksPath=/dev/null` or `--no-verify`) stays the
intended escape for a wedged push, with one obligation: record the reason on
the PR. A disclosed once-off bypass is accepted; an undisclosed one becomes
invisible precedent.
