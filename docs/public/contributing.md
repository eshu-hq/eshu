<!-- docs-catalog
title: Contributing, Documentation Style, Agent Workflows, and License
description: Covers how to contribute to Eshu, work with AI coding agents, write public documentation, and comply with MIT and third-party licenses.
type: project
audience: contributor, maintainer
entrypoint: false
landing: false
-->

# Contributing

The canonical contributing guide lives at
[CONTRIBUTING.md](https://github.com/eshu-hq/eshu/blob/main/CONTRIBUTING.md) in
the repository root (PR guidelines, Go toolchain, git hooks, and required local
checks). For parser architecture, testing, and verification workflows, see
[DEVELOPING.md](https://github.com/eshu-hq/eshu/blob/main/DEVELOPING.md).

## Ways to contribute

- **Fix or extend the core** — start from
  [CONTRIBUTING.md](https://github.com/eshu-hq/eshu/blob/main/CONTRIBUTING.md)
  and [DEVELOPING.md](https://github.com/eshu-hq/eshu/blob/main/DEVELOPING.md).
- **Add language or IaC support** — see
  [Contributing Language Support](contributing-language-support.md).
- **Add a collector or extension** — see
  [Collector Authoring](guides/collector-authoring.md) and
  [Extend Eshu](extend/index.md).
- **Author a correlation rule pack** — see
  [Correlation Pack Authoring](guides/correlation-pack-authoring.md).
- **Improve public docs** — follow the [Documentation style guide](#documentation-style-guide) below.
- **Propose a hard-to-reverse change** — record it in
  [Decisions](decisions/index.md).

## Coding with AI agents

Eshu is heavily developed with AI coding agents under the same engineering bar
as humans: **accuracy first, performance second, concurrency third**.

### Start every session here

1. Read root `AGENTS.md` (mandatory operating policy, not optional advice).
2. Read the `README.md` and `doc.go` in every package you will touch.
3. Trace the runtime flow end to end (entry point, input, persistence,
   consumer, transaction/async boundaries, retry path, invariants) before
   editing code.
4. Write a failing regression test before fixing a bug.

Give concrete tasks (naming the package, flow, and expected proof) rather than
open-ended prompts like "clean this up."

| Change type | Proof to ask for |
| --- | --- |
| Bug fix | Failing regression test first, then focused passing test |
| Graph/query/correlation truth | Fixture intent, reducer graph truth, and API/MCP truth agreement |
| Performance-sensitive path | Before/after benchmark or measurement plus observability signals |
| Concurrency or queue behavior | Idempotency, retry, ordering, contention, and dead-letter proof |
| Docs-only change | Code/config source verified plus strict docs build |
| Helm or Compose change | Render/lint or focused Compose proof |

### What agents must not do

- Never remove Mermaid diagrams explaining runtime, data, or concurrency flow
  unless replaced with a clearer, accurate diagram.
- Never replace package-local agent rules with vague summaries.
- Never add AI attribution to commits, PRs, or docs.
- Never push directly to `main` or `master`.
- Never ship serialization (fewer workers, batch size 1) as a concurrency fix.
- Never claim work is ready without listing the commands or runtime proof run.

## Documentation style guide

Use these rules when adding or revising pages under `docs/public/`. Automated
checks catch shape problems, not whether a page tells a coherent story — read
every edited page as its intended reader. Set the hidden `<!-- docs-catalog ... -->`
metadata block per the
docs-catalog metadata reference.

### Choose the page type and home

| Reader need | Page type | Home |
| --- | --- | --- |
| Learn through a guided exercise | `tutorial` | `docs/public/tutorials/` or `getting-started/` |
| Complete a specific task | `how-to` | `docs/public/use/` or `guides/` |
| Understand a durable mental model | `concept` | `docs/public/concepts/` |
| Look up an exact contract or option | `reference` | `docs/public/reference/` |
| Run or recover Eshu safely | `operate` | `docs/public/operate/` |
| Explain project policy or participation | `project` | `docs/public/` |
| Record reproducible public evidence | `proof` | `docs/public/reference/` (maintainer logs go in `docs/internal/`) |

Keep one canonical page per topic and link instead of duplicating. Split a page
if its answer combines both "understand" and "configure." Generated reference
pages must carry a generated marker, name their generator, and have a drift
check; edit the source or generator, not the output.

### Voice, headings, diagrams, and code examples

- **Voice**: Address the reader as "you," use imperative verbs for steps,
  active voice with named actors, present tense for current behavior (mark
  planned behavior as planned), concrete numbers instead of vague words like
  "fast" or "easy," define Eshu terms on first use, and put caveats beside the
  claim they qualify.
- **Headings**: One H1 in sentence case, shallow hierarchy (at most three
  levels), specific labels (avoid "Overview" or "Miscellaneous"), and no raw
  issue numbers, internal phases, or team names in public headings.
- **Diagrams**: Add Mermaid diagrams only when relationships, transitions, or
  boundaries are hard to hold in prose; keep labels short and explain the
  takeaway nearby for screen readers.
- **Code examples**: Tag every fence with its language (`bash`, `json`, `yaml`,
  `text`), omit shell prompts, separate commands from output, state working
  directory and prerequisites, use descriptive placeholders (`<repository-url>`),
  verify commands/flags/env vars against code-owned sources, and never include
  real credentials, private hostnames, or machine-specific paths.
- **Links**: Use descriptive link text and relative Markdown links between
  public pages so strict MkDocs builds catch broken paths.

### Verification before opening a docs PR

```bash
bash scripts/verify/docs-catalog.sh
bash scripts/verify/docs-contradiction.sh
bash scripts/verify/docs-refs.sh
bash scripts/verify/docs-cli-env-refs.sh
uv run --with mkdocs --with mkdocs-material --with pymdown-extensions \
  mkdocs build --strict --clean --config-file docs/mkdocs.yml
git diff --check
```

Run `make pre-pr` at the late promotion point before pushing to execute the
full path-selected preflight.

## License

Eshu is licensed under the MIT License.

```text
MIT License

Copyright 2025-2026 eshu-hq

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Third-party data

Eshu vendors a snapshot of [endoflife.date](https://endoflife.date) per-product
data (`nodejs`, `go`, `python`, `ruby`, `php`, `rust`, `terraform`, and
`dotnet` under `go/internal/env/eol/snapshots/`, fetched 2026-10-26) from
[endoflife-date/endoflife.date](https://github.com/endoflife-date/endoflife.date)
under the MIT License (`Copyright 2020 endoflife.date contributors`).
