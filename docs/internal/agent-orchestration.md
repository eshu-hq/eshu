# Agent Orchestration Model

This document is the canon for **how Eshu work is executed across multiple
harnesses and models without losing quality.** It applies whether the work
runs in Claude Code, Codex, opencode, pi, or any future harness, and regardless
of provider, model family, or reasoning tier.

It exists because Eshu is worked through a **tiered model economy**: expensive
reasoning is reserved for decisions that need it, while bounded implementation
can use an execution-focused model. The workflow must hold the same quality bar
regardless of provider or price tier.

> This is a design contract, not a tutorial. Harness-specific wiring lives in
> each harness's config; the binding rules live in `AGENTS.md`.

## The one principle

**With execution-focused agents, prose is never the quality mechanism.** A model
will paraphrase, skim, or ignore parts of any rule file. Quality therefore
comes from two things a model cannot paraphrase away:

1. **The gate floor** — CI (and local hooks) that pass or fail the same way no
   matter who wrote the code. See [Gate Floor](#the-gate-floor).
2. **Scope and tool boxing** — a weak model receives a *narrow, pre-verified
   task* and *restricted tools*, never trust. The user or active primary agent
   scopes the work; a reviewer checks the judgment; the gates catch the mechanics.

Build for the assumption that an executor may miss half the prose. The agent
prose only routes role → permissions → tools; it is not the thing that protects
the codebase.

## Three layers

| Layer | Artifact | Property |
| --- | --- | --- |
| **Constant floor** | CI workflows (`.github/workflows/`), local hooks | Runs identically for every harness and model. The only truly model-independent guarantee. |
| **Shared brain** | `AGENTS.md`, and the `eshu-agent-kit` (skills, `roles.json`) | One rule and method canon, plus one role/model manifest. |
| **Role shims** | Per-harness agent configs (`.opencode/agent/*.md`, `.claude/agents/*.md`, `.codex/agents/*.toml`, `.cursor/agents/*.md`, `.agents/agents/*.md` for Muse) and Codex/Muse launchers | Thin `(role + permissions + model)` bundles. No rulebook copies — the method lives in the skill they load. |

The shared brain is loaded by every harness through its native mechanism:
Claude Code, Codex, and opencode all read `AGENTS.md` natively; per-directory
`AGENTS.md` files scope rules for Codex
and for Claude Code. There is no `CLAUDE.md`: it would make Claude read it
instead of every `AGENTS.md`, and `scripts/verify-agent-canon.sh` refuses one.
The shared skills and role bindings live in the `eshu-agent-kit`, which this
repo pins in `.agent-kit-version`. None of them are stored here: the kit
installer materializes them locally, putting every skill in the harness trees
under its harness-visible name.

## Roles, models, and tools

An agent earns its existence when it has a distinct **job or tool boundary**.
Knowledge differences belong in skills. The `-deep` variants are explicit
escalation points for the same job and skill body, so the coordinator can choose
a stronger model without copying the method. OpenCode roles pin their tier model
in the tracked file, from `models.opencode` in the kit's `agents/roles.json`, like the
codex and claude bindings do. Under that contract, the opencode roster is:

| Role | Runtime model binding | Tools | Responsibility |
| --- | --- | --- | --- |
| **Scanner** (`scan-eshu`) | pinned `fast` tier | read-only | Gather bounded evidence and return a cited handoff. |
| **Executor** (`develop-eshu`) | pinned `workhorse` tier | full write, **one surface at a time** | Implement one scoped task and run focused proof; the coordinator owns promotion and publication. |
| **Debugger** (`debug-eshu`) | pinned `workhorse` tier | **read, no write** | Diagnose to root cause from available observations; request command results from the coordinator when the harness blocks shell execution. |
| **Performance engineer** (`perf-eshu`) | pinned `workhorse` tier | **read, no write** | Analyze measurements through `eshu-performance-rigor`; route proven code changes to the executor. Loads [`performance-map.md`](performance-map.md). |
| **Reviewer** (`review-eshu`) | pinned `workhorse` tier | **read, no write** | Run `eshu-code-review` against final diffs and PR evidence. Keeps judgment separate from authorship. |

`debug-eshu-deep`, `perf-eshu-deep`, `develop-eshu-deep` and
`review-eshu-deep` inherit their base role's method and access but use the deep
tier. `arbiter-eshu` is read-only and runs on its own arbiter tier: it decides a
design fork, a disputed finding, a waiver, or an irreversible act, and returns
a ruling that starts with `RULING:` as its final message; the coordinator
records it. The manifest is the only place to change
their model choices or shared role instructions.

Concurrency is a conditional method, not a separate job: the debugger,
performance agent, developer, or reviewer loads `concurrency-deadlock-rigor`
when the surface involves races, leases, queues, or shared-state ordering.

`ask-eshu` (read-only Q&A) is intentionally **deferred**: it overlaps
opencode's built-in `explore`/`plan` agents and its name collides with Eshu's
own Ask product surface (`POST /api/v0/ask`). Add it only when a distinct need
appears.

OpenCode role files bind their tier model from the kit's `agents/roles.json`
`models.opencode`, the same way the codex, claude, and muse bindings do.
A contributor without those providers, or wanting different economics, edits
the kit's manifest and re-runs its generator. A config-layer `agents` entry
does NOT override the role shim: the tracked Markdown frontmatter wins on
OpenCode v2.3.0 (probed across the global `agent` and `agents` keys and the
project `.opencode/opencode.jsonc`), so only an explicit per-dispatch
`model` argument overrides it. OpenCode provides no credit-aware automatic
provider failover; when a provider is exhausted, override the model or
restart with another override.

The override that works is an explicit model on the dispatch itself, or the
kit's launcher, which resolves the tier model from the manifest:

```bash
python3 scripts/agent-roles.py muse-exec perf-eshu 'task'
```

### Default model bindings by tier

The tracked choices live in the kit's `agents/roles.json`; the table below describes
the routing rule. Match model capability to task difficulty, then pick the
role for the harness in play:

| Tier | Reach for it when | Role examples |
| --- | --- | --- |
| **Arbiter** | a design fork, disputed finding, waiver, or irreversible act that evidence alone cannot settle | `arbiter-eshu` |
| **Deep** | difficult cross-system root cause, architecture, intermittent performance, concurrency or schema implementation, final review of a difficult diff | `debug-eshu-deep`, `perf-eshu-deep`, `develop-eshu-deep`, `review-eshu-deep` |
| **Workhorse** | default implementation, diagnosis, performance, review | `develop-eshu`, `debug-eshu`, `perf-eshu`, `review-eshu` |
| **Fast** | bounded evidence scans and lookups | `scan-eshu` |

**Kimi K3** sits outside the ladder — it has no cheaper variant to downshift to,
so run it **always at high effort**, reached for deliberately as a strong
cross-family workhorse or as an independent verifier in adversarial-verification
passes (a different model lineage catches what a single family rationalizes
away).

The manifest currently maps these tiers to Claude Haiku/Sonnet/Opus,
Codex Luna at high effort and Sol at medium or high effort, `muse-spark-1.3`
at low/high effort with `muse-wonder-full-1.0` at xhigh for the deep tier,
and OpenCode DeepSeek Flash at the low variant with
DeepSeek V4 Pro at the high or max variant. The arbiter tier is Claude Fable and Codex Astra, both
at high effort rather than xhigh to limit token cost on those models,
`muse-wonder-full-1.0` at xhigh, and OpenCode MiniMax-M3, a family distinct from both OpenCode
build tiers; MiniMax-M3 exposes no effort variants, so its pin is the bare
model reference. The OpenCode `#variant` suffix is how that harness carries
reasoning effort, the peer of the `effort` field the other harnesses use.
When a Codex spawn tool selects a custom role, that role file takes
precedence over a spawn model override. If custom-role selection is absent,
the coordinator passes the manifest model and effort explicitly or uses
`codex-exec`. The main session model is independent. The coordinator selects
the tier when it dispatches; a leaf agent does not downgrade its own model.
Muse spends `muse-wonder-full-1.0` only on its deep and arbiter tiers (xhigh).

### Goal and skill prompts

The normal entry point is a goal that names project skills. The user does not
need to name a role or invoke `agent-roles.py`. The three project
`UserPromptSubmit` hooks run `scripts/goal-role-router.py` for explicit
`/goal` or `GOAL:` prompts with named Eshu skills. It reads the kit's
`agents/roles.json` and injects candidate phase roles with model, effort, and
access into the coordinator's context. The hook does not launch a worker;
an explicit `/goal goal.txt` or `goal.md` reads up to 64 KiB from the
workspace or the matching Claude session scratchpad. The Claude/Muse goal
refresher stores its contents for later turns.
The coordinator owns the goal and loads its skills. At each bounded phase it
checks the actual work against the candidates and applies the selected role's
model, effort, access, and instructions when delegating. A long issue goal can use
`scan-eshu` for evidence, `debug-eshu` for an unknown cause, `develop-eshu` for
a proved fix, and `review-eshu` for an independent final diff. It does not
assign the entire goal to the first matching role.

Skill names describe methods, not automatic model switches. For example,
`eshu-issue-driver` stays with the coordinator, `eshu-diagnostic-rigor` helps
identify a diagnosis phase, and `concurrency-deadlock-rigor` refines the worker
handling a race or lease. The coordinator preserves explicit phase ordering,
ownership, and model choices in the goal. Small coupled work can stay in the
main session; its selected model remains unchanged. Model savings come from
bounded child work routed to the manifest tier.
OpenCode roles bind the same manifest tiers through their frontmatter model
reference.

### Task-to-skill map

Use this lookup for ordinary tasks as well as goal phases. The skill body in
the installed skill trees remains the source of truth for its method.

| Task | Skill |
| --- | --- |
| Diagnose unexplained runtime, backend, or queue behavior | `eshu-diagnostic-rigor` |
| Benchmark, optimize, or validate a performance claim | `eshu-performance-rigor` |
| Postgres SQL, schema, transactions, locks, or queue claims | `eshu-postgres-rigor` |
| Go code or tests | `golang-engineering` |
| Cypher, graph queries/writes/indexes, backend dialect | `cypher-query-rigor` |
| Workers, leases, retries, shared state, queue ordering | `concurrency-deadlock-rigor` |
| Correlation, materialization, deployment tracing, query truth | `eshu-correlation-truth` |
| Eshu MCP/API calls or bounded tool contracts | `eshu-mcp-call-rigor` |
| Facts, projected truth, query shapes asserted by B-7; cassettes or B-12 snapshot | `eshu-golden-corpus-rigor` |
| Fact kinds, payload schemas, SDK contracts, registry or fixture packs | `eshu-contract-rigor` |
| Release, version, image, Helm, or GitHub Release | `eshu-release` |
| Package README, doc.go, scoped AGENTS.md | `eshu-folder-doc-keeper` |
| Telemetry contracts, coverage, dashboards, missing signals | `telemetry-coverage-discipline` |
| Generators and committed outputs | `generator-script-discipline` |
| Security-scan workflow or scanner failures | `eshu-security-scan-gates` |
| Issue/epic work explicitly requested through closure | `eshu-issue-driver` |
| Final diff, pre-push review, merge-readiness | `eshu-code-review` |
| Resolve review threads after verified fixes | `resolve-review-threads` |
| Resume, handoff, PR monitoring, liveness, worktree cleanup, rebase and re-verify | `eshu-session-lifecycle` |
| Executor self-check before a branch goes to a reviewer | `eshu-executor-preflight` |
| Write or polish a PR, issue, review reply, doc, or owner report | `eshu-publish` |

### Where the model binds

A tier is repo policy; the binding is per-harness and lives on the **role**, not
on the skill. The canonical skill body stays one byte-identical file behind
the Claude and Codex discovery links. The kit's `agents/agent-roles.py generate`
renders the native role shims from the kit's `agents/roles.json`, including
OpenCode's permission frontmatter. OpenCode read roles have shell execution
denied, so a coordinator supplies any command output their proof needs.
The kit's `agents/agent-roles.py check` runs in the kit's own CI, so a stale
binding fails locally and in CI.

Every role can exchange task messages with its coordinator or named peers when
its harness exposes native agent messaging. This is separate from dispatch:
leaf roles still do not spawn agents, and a peer message cannot grant user
approval or change permissions. Claude's read-role tool allowlist includes
`SendMessage`; its write role inherits the available tool pool without a new
deny rule. Codex enables multi-agent tools by default; the collaboration
runtime supplies messaging to spawned roles, including read-only ones, without
a per-role permission field. Standalone `codex-exec` sessions have no parent
peer roster. Muse's headless role launcher also has no in-process teammate
roster; a Muse session can use `muse session-message` only when it knows a target
session. The shared messaging instruction applies when a role has a reachable
coordinator or peer.

Claude applies a role's frontmatter only when the named agent type is actually
selected. A per-invocation model overrides its `model:` field; agent-team
teammates do not preload its `skills:` field, so their task or role body must
load the skill explicitly. Check `/tasks` for the running role and model when
the chosen model matters. A resumed teammate may also lose a project role's
definition until the agent file's folder is trusted.

For an active Claude `/goal`, the `Agent` PreToolUse hook removes an unrequested
model override from a named Eshu role call. The role's frontmatter then selects
the manifest model. If the owner's goal names a Claude model, the hook leaves
model selection to the coordinator; unknown or unnamed agent types are also
untouched. The goal hook still provides phase hints, so the coordinator must
select the named role for this guard to apply.

| Harness | Role artifact | Model binding | Read-only boxing |
| --- | --- | --- | --- |
| Claude Code | `.claude/agents/*.md` | `model:` and `effort:` in the role frontmatter | withheld `Edit`/`Write` tools |
| opencode | `.opencode/agent/*.md` | `models.opencode` tier → `model:` frontmatter; the `#variant` suffix carries effort | V2 `permissions:` rules deny `edit` and `shell` for every read role; every role also denies `subagent` (leaf) |
| Codex | `.codex/agents/*.toml`; `scripts/agent-roles.py codex-exec ROLE TASK` when custom-role selection is unavailable | `model` and `model_reasoning_effort` in the role file or launcher arguments | `sandbox_mode = "read-only"` in the role file; `--sandbox read-only` in the launcher |
| Muse Code | `.agents/agents/*.md`; `scripts/agent-roles.py muse-exec ROLE TASK` when a headless session is wanted | Native `subagent_spawn` applies the definition's `model:` (proven live 2026-10-18: review-eshu → `muse-spark-1.3`, arbiter-eshu → `muse-wonder-full-1.0`); workflow children take explicit per-call model/effort; `.muse/hooks/guard-spawn.sh` (PreToolUse) blocks unknown `*-eshu` roles and wrong-tier explicit overrides; `--model`/`--reasoning-effort` in the launcher | prose read-only rules in the role body; `--permission-profile :read-only` for read roles in the launcher |
| Cursor | `.cursor/agents/*.md` | `model: inherit`: the session's model (Auto when the session is on Auto). Cursor also loads the `.claude/` and `.codex/` shims and would run their pinned models; the same-named `.cursor/` shim wins, so `-deep` and arbiter roles run the session's model too | `readonly: true` for every read role (no file edits, no state-changing shell commands) |

Muse discovers project role definitions only under `.agents/agents/` (frontmatter `name:` required and authoritative);
its launcher runs one role as a headless session instead of a spawned child. Its read-only profile may prevent a diagnostic or
performance role from running a proof that writes local artifacts. OpenCode's read roles
cannot run shell commands, and Cursor's `readonly: true` roles cannot run
state-changing ones. In each case, the coordinator should run blocked
proof separately and pass the result back. When a Muse goal and skill prompt
calls for a bounded role, the coordinator selects the manifest tier and either
uses its native child tool with that configuration or invokes `muse-exec`
itself; the user does not run the launcher.

Codex custom role files bind models only when the active spawn tool selects
the named role. Codex 0.158.0 did so: a `debug-eshu` child resolved to Sol while
the parent used Luna. The older 0.156.1 CLI/app schema exposed a task name and
optional model override, but no custom-role selector. A child merely named
`debug_eshu_deep` does not load `debug-eshu-deep.toml`. If the active spawn tool
cannot select the role file, the coordinator can invoke
`scripts/agent-roles.py codex-exec ROLE TASK` (the kit installs that launcher
into the consumer's `scripts/`). The user still supplies only the goal and
skills. The launcher starts a separate headless Codex session with the model,
effort, role instructions, and sandbox from the kit's `agents/roles.json`;
it is not a spawned child of the coordinator. Check the CLI startup banner for
the resolved model and effort. Do not report task-name dispatch as role routing.

For new trusted Eshu sessions, `.codex/config.toml` defaults the coordinator
and the generic child fallback to GPT-6 Luna at high effort. The trusted spawn
hook blocks generic child requests, so this fallback matters when the hook is
untrusted or unavailable. A CLI model selection overrides the coordinator
default. When a spawn selects a custom Eshu role, its role file supplies the
manifest tier instead of the generic child default. The guard leaves explicit
per-spawn model fields untouched; verify the resolved child model and only
request an override when the owner asks for it.
Routine workhorse roles currently use GPT-6 Sol at medium effort, and deep
roles use Sol at high effort. Check the resolved model when spawning and audit
actual usage after long goals. The Codex spawn `PreToolUse` hook requires a
manifest-backed Eshu role; its canonical matcher was proved on CLI 0.158.0.
New or changed hook definitions must be trusted with `/hooks` before they run.

The reviewer uses the same skill in all five:
[`.claude/agents/review-eshu.md`](../../.claude/agents/review-eshu.md),
[`.opencode/agent/review-eshu.md`](../../.opencode/agent/review-eshu.md),
[`.cursor/agents/review-eshu.md`](../../.cursor/agents/review-eshu.md),
[`.codex/agents/review-eshu.toml`](../../.codex/agents/review-eshu.toml), and
[`.agents/agents/review-eshu.md`](../../.agents/agents/review-eshu.md) — tracked bindings running the same `eshu-code-review` skill;
Muse loads that skill through workspace discovery when the launcher passes `--trust-workspace`.

Codex discovers a role file from each config layer's `<config_folder>/agents/`
directory. The repo's own layer is the `.codex/` folder at the checkout root
(the same layer `.codex/config.toml` already uses), so a role committed there is
project-scoped and tracked.

**A directory-discovered role file must define a non-blank
`developer_instructions`.** That path parses with `role_name_hint: None`
(`codex-rs/agent-roles/src/loader.rs:303`), which sets `require_present` on the
validator (`agent_role_config.rs:67-71`, `:134-157`). A role missing the field
does not fail loudly: it is logged as a startup warning and **silently dropped**
(`loader.rs:305-308`), so its `model` never binds and the role simply is not
there. Treat a Codex role that appears to do nothing as this defect until
proven otherwise. The field is also where a Codex role's prose belongs — it is
the counterpart of the Markdown body in the Claude and opencode twins. That layer is **disabled while the checkout is
untrusted**: add the worktree path under `[projects."<path>"] trust_level =
"trusted"` in `~/.codex/config.toml`, and note that trust is keyed by absolute
path, so a second checkout of the same repo needs its own entry. A
`[profiles.<name>]` in `~/.codex/config.toml` remains the way to run a whole
Codex *session* at a chosen tier; the role file binds a spawned reviewer only
when the spawn tool offers a custom-role selector.

Codex's `read-only` preset gates internet access behind approval as well as
writes, and a reviewer needs the network for the live GitHub truth the skill
requires. A user-level `approval_policy = "never"` returns that call as a
failure rather than prompting, so the role sets `approval_policy =
"on-request"`. That does not widen the write boundary: read-only still refuses
edits, and an approval prompt for one is the signal that the reviewer is doing
something it should not.

Every harness role file except Cursor's session-inheriting shims pins its tier
model. That is not one contributor's economics: Workhorse is the tier this repo
already declares for review in the table above, so the pins transcribe repo
policy. Contributors without a pinned provider change the agent key in their
local config (the `OPENCODE_CONFIG_CONTENT` example above), not the tracked
role file.

## The handoff contract

This is where a multi-model pipeline lives or dies. The user, built-in planning
agent, or any other coordinator must hand the executor a **machine-followable
task spec**, not prose. A loose handoff makes an executor flail; a tight one
makes it reliable.

Every implementation handoff MUST contain:

1. **Surface** — the exact file(s) to touch, one ownership boundary only.
2. **Acceptance test** — the failing test that defines "done" (the TDD seed).
3. **Gate commands** — the exact commands to run and paste before claiming
   done (the relevant subset of [Verification Defaults](#the-gate-floor)).
4. **Out of scope** — explicit boundaries the executor must not cross.
5. **Ownership / parallel-work note** — which other surfaces are active, read
   live (`gh pr list`, `git worktree list`); never hard-coded issue numbers.
6. **Performance packet when applicable** — primary metric boundaries,
   baseline manifest, proven hypothesis, exactness/concurrency evidence, current
   total, target gap, candidate-stage seconds, maximum/expected recoverable
   seconds, minimum worthwhile win, measured resource envelope, reference
   profile, and absolute-target applicability.
7. **Head line** — the branch name and `HEAD=<sha> BASE=<sha> RE:<request-id>`, as
   [eshu-session-lifecycle](../../.claude/skills/eshu-session-lifecycle/SKILL.md#messages-name-their-head)
   defines it, so a receiver can tell a stale request from a live one.

The raw material already exists in the project skills and `eshu-issue-driver`.
Render that spec format on every handoff before dispatching implementation.

## Dispatch

The user or active primary agent delegates through the harness's subagent
mechanism (in opencode, the **subagent tool**) or invokes a role through a
launcher. The
executor, debugger, performance engineer, and reviewer are leaf agents — they
run as `mode: subagent` (child sessions only) and their own
`subagent` permission is denied, so they cannot dispatch further. Aggregation and
sequencing stay with the user or primary agent.

Routing: bounded lookup → `scan-eshu`; implementation → `develop-eshu`; unknown-cause failure → `debug-eshu`
(returns a root cause, then `develop-eshu` implements the fix); bottleneck /
regression / tuning → `perf-eshu` (returns measurements, then any code change
routes to `develop-eshu`); final diff / PR readiness → `review-eshu`. The
`-deep` variants take the difficult cases of the same phases, and a decision
the evidence cannot settle → `arbiter-eshu`. One
surface per dispatch, always with the full handoff contract, sequenced
accuracy-before-performance per the Life Motto.

For performance investigation and debugging, the coordinator MUST use subagents
or role agents when the work can be safely split into bounded lanes: live issue
state, caller inventory, old/new query-shape proof, test discovery, and log or
CI review are good splits. Do not delegate implementation until the cheap proof
has proven the theory and the handoff packet names the exact surface, failing
test, gate commands, required project skills, and out-of-scope boundary.

Judgment-heavy performance and debugging work MUST escalate to
`perf-eshu-deep` or `debug-eshu-deep`. If its mapped model is unavailable, use
the nearest high-reasoning model and record the substitution in the handoff. Long waits,
build polling, and GitHub bookkeeping remain coordinator or script work, not
frontier-model work.

Commit before dispatching any subagent. A subagent scoped as read-only has
still reverted a production fix while probing whether a test was tautological
— the reviewer's own tools were not the boundary that mattered, and a
committed HEAD was the only reason the fix was recoverable. Never hand a
subagent a working tree the dispatcher cannot restore.

Re-verify a subagent's findings before acting on them, and before relaying
them to another agent as verified. A subagent's report is a claim, not
evidence: the dispatcher checks it against the source, the diff, or a rerun
before treating it as settled, and never forwards it as "confirmed" on the
strength of the subagent's own confidence.

While a dispatched agent is in flight, check its liveness at most every 60
seconds. Liveness means its process is still running, it has produced new
commits, or the harness reports it active — never a file's mtime, which a
thinking agent leaves untouched for long stretches while still working.

## The gate floor

The floor is **strong**: the following dimensions are enforced by a blocking CI
gate on every PR, so a defect from any model is caught regardless of its
discipline.

- Go unit tests, the **race detector**, `golangci-lint` (incl. the custom
  500-line file-cap plugin), and `gofumpt` formatting (`test.yml`,
  `race-graph-writes.yml`).
- Structural drift gates: OpenAPI ↔ handler, telemetry coverage, route
  coverage, contract source-of-truth, operator dashboard, and skill roundtrip
  now run as dynamic path-filtered gates inside `static-contract-gates.yml`,
  alongside MCP schema + capability inventory (`mcp-schema-drift.yml`) and
  golden-corpus correlation edges (`golden-corpus-gate.yml`).
- Security: trivy (fs), gosec, govulncheck (`security-scan.yml`).
- Docs build `mkdocs --strict`, license headers, whitespace hygiene
  (`test.yml`).
- Frontend typecheck / lint / test / e2e-mock (`frontend.yml`, path-filtered).

CI is the mechanical backstop, not proof that an implementation is
architecturally or semantically correct. `verify-agent-hygiene.yml` now blocks
root-canon drift, AI attribution, missing shared-skill discovery links, and
OpenCode Git-policy contradictions. The mandatory independent
`eshu-code-review` remains the judgment gate for final diffs.

## Where rules live

Rules live **once**, in `AGENTS.md`.
Agent files do **not** restate the rulebook — that is the drift hazard, and it
multiplies with every new agent.

There is one deliberate exception, governed by a single rule:

> **Inline only role boundaries or actions whose ambiguity can mutate external
> state before CI runs. Everything CI enforces, let CI enforce.**

CI already hammers `rg`-not-`grep`, the 500-line cap, formatting, tests, root
canon, skill discovery, and attribution, so those need no inline repetition.
Push target/transport, worktree discipline, external writes, and
escalate-when-unclear remain worth inlining because a wrong action happens before
CI can reject it.

The same test decides what belongs in a harness hook. A hook fires on an action,
before a diff exists, which is the only way to reach a failure CI cannot see —
a skill nobody loaded, two live gates contending for one port, a session that
came back from compaction without its rules. [Agent Hooks](agent-hooks.md)
covers the files, why they are per-harness rather than symlinked, and the gate
that keeps the skill-nudge table from rotting.

## Token-budget optimization

Use focused local proof for discovery and reserve the expensive promotion gate
for a branch that has already survived design review. The order is:

1. Executor completes TDD implementation and focused local proof.
2. Run a preliminary full `eshu-code-review` on the final rebased diff. A rebase
   may follow the Rebase Waiver table in that skill instead. Fix every
   P0, P1, and blocking P2 finding and repeat until the verdict is
   `P0=0, P1=0, P2-blocking=0`, with every deferred P2 tracked in a linked
   issue with the owner's agreement quoted in the PR, and named there with its
   severity-table category.
3. Capture a `ci-gates review-attest` receipt for the clean preliminary review.
4. Only when the branch is otherwise ready to push, run `make pre-push` once
   per PR, on the push that opens it (`make pre-pr` only per agent-verification-details).
5. Verify the receipt against the exact post-preflight inputs. A match replaces
   a duplicate full semantic review. Any changed base, diff, worktree, claims,
   packet, or verdict invalidates it. A rebase follows the Rebase Waiver table in
   `eshu-code-review`. Any other change restarts the affected proof and review.
   A deferred P2 is already tracked and a P3 is cosmetic; neither does.
6. Push the reviewed diff, open or update the PR, then use CI and external
   reviews as authoritative post-push gates. No edit may occur between the final
   clean review and push.

This maximizes the value of every frontier token: judgment, not janitorial.

For performance work, the strongest diagnostic model stops after it localizes
the bottleneck, proves or rejects the theory, interprets the evidence, and
writes the implementation packet. An execution-focused model owns bounded TDD
implementation. Scripts or the coordinator own builds, remote/CI polling,
GitHub bookkeeping, and cleanup. Long waits are not frontier-model work.

## Per-harness wiring

The pattern is identical for every harness — thin config pointing at the shared
brain and the same gate floor:

- **opencode** — `.opencode/opencode.jsonc` (`AGENTS.md` loads natively;
  the installed skill trees are an auto-discovered compatibility source) +
  `.opencode/agent/*.md` role/permission
  shims. Tracked shims pin only manifest tier models, not personal model choices.
- **Codex** — root + per-directory `AGENTS.md`, `.codex/agents/*.toml`, `.codex/hooks.json`, plus installer-generated `.codex/skills/`.
- **Claude Code** — root + per-directory `AGENTS.md`, `.claude/agents/*.md`, plus installer-generated `.claude/skills/`.
- **Muse Code** — `AGENTS.md`, the installed project skills, and
  `python3 scripts/agent-roles.py muse-exec ROLE 'task'` for model and permission
  routing. `--dry-run` prints the resolved invocation without starting a model.
- **Cursor** — reads `AGENTS.md` and the installed skill trees natively, plus
  `.cursor/agents/*.md` role shims that inherit the session model.
- **pi / future** — same: an instructions pointer at `AGENTS.md`, a skills
  pointer at the installed skill trees, and reliance on the CI floor.

No harness gets a private copy of the rules. New harness = new thin pointer,
nothing more.
