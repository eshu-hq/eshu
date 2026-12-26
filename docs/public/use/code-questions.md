<!-- docs-catalog
title: Ask code questions
description: Gives CLI, HTTP, and MCP examples for asking code, call-graph, dependency, and code-divergence questions.
type: how-to
audience: practitioner
entrypoint: true
landing: false
-->

# Ask code questions

Start with a symbol, file, repository, or phrase. Eshu works best when the
question names the thing you want to inspect.

Before using the CLI examples, start an Eshu API and index the repository you
want to query (Local Compose serves the API at `http://localhost:8080` by
default), with `eshu` installed on `PATH`.

## Ask from the CLI

These commands call the HTTP API (pass `--repo` or `--repo-id` when a symbol
name appears in multiple repositories):

```bash
eshu analyze callers process_payment
eshu analyze calls process_payment
eshu analyze chain main process_payment
eshu analyze deps shared-auth-lib
eshu analyze dead-code --repo payments-api
eshu stats payments-api
```

## Ask from an MCP client

- "Find `process_payment` and show where it is defined."
- "Who calls this function across indexed repos?"
- "Show the shortest call chain from `main` to this handler."
- "Find dead-code candidates in this repository."
- "Which files import this package?"
- "What is the blast radius if this module changes?"

Ask for supporting evidence when making a change:

> Use Eshu. Search the indexed repos, show the files and symbols involved, and
> explain what evidence supports the answer.

Verify that every response cites repositories, files, or symbols; repeat with
`--repo` or `--repo-id` if results span multiple repositories.

## Find parallel implementations

Eshu's code-divergence report deterministically detects places where a
repository grew multiple ways of doing the same thing (no LLM judges
duplicates). Every finding is labeled `derived`, never `exact` — a maintainer
must confirm it.

**Availability:** The three divergence tools (`find_code_divergence`,
`report_code_divergence`, `investigate_code_divergence`) run on local profiles
only. Production-profile servers omit them from `tools/list` and fail closed
with `unsupported_capability` on direct calls until remote validation lands.

### The five finding kinds

| Kind | Meaning | Detected from |
| --- | --- | --- |
| `parallel_implementation.exact` | Two or more functions in different files with the identical token stream (comments/whitespace stripped). | Equal `body_fp_exact` fingerprints |
| `parallel_implementation.renamed` | Identical structure after alpha-renaming identifiers and literals. | Equal `body_fp_renamed` fingerprints |
| `parallel_implementation.drifted` | Near-duplicate pairs nominated by token-shingle LSH sketches whose exact Jaccard similarity clears the threshold. | Reducer-verified Jaccard (`similarity` reported) |
| `parallel_implementation.wrapper_bypass` | Most callers reach target `T` through high-fan-in wrapper `W`, while a minority call `T` directly. | One-hop `CALLS` fan-in around a qualified wrapper |
| `parallel_implementation.convention_outlier` | Within a same-role cohort (interface implementers, router handlers, same-role siblings), the majority calls helper `H` while reported members do not. | Cohort majority vote over bounded `CALLS` rows |

Graph kinds carry weakest-edge `confidence`: an `inferred` `CALLS` edge never
produces a high-confidence bypass or outlier claim. Fingerprints
(`body_fp_exact`, `body_fp_renamed`, `body_sketch`, `body_shingles`,
`body_token_count`) stay store-internal in `code_function_fingerprint` and are
stripped from entity rows; read `fingerprint` from the divergence report.

### Start with the rollup, then page and drill in

```bash
eshu analyze divergence --repo my-service --report --top 3
eshu analyze divergence --repo my-service --kind drifted --limit 25
eshu analyze divergence --repo my-service --report --include-tests
```

HTTP and MCP equivalents:

- Rollup: `POST /api/v0/code/divergence/report` / `report_code_divergence`
  (`repo_id`, `top_per_kind` default `3` max `10`, `include_tests` default
  `false`). Returns `counts` (all five keys always present), `total`, `top`,
  `truncated` (content families hydrate up to 500 groups; `wrapper_bypass`
  qualifies up to 200 families; `convention_outlier` sweeps the full cohort),
  `suppressions`, and `source_backend` (`postgres_content_store` or `+graph`).
- Paged list: `POST /api/v0/code/divergence/findings` / `find_code_divergence`
  (`limit`/`offset` in score-desc, finding-id order).
- Drilldown: `POST /api/v0/code/divergence/investigate` /
  `investigate_code_divergence` (`repo_id`, `kind`, `fingerprint` — target
  entity ID for `wrapper_bypass`, cohort address + majority callee for
  `convention_outlier`).

Each finding carries `members` (file path, line range, package, token count,
`source_handle` for `get_file_lines`/`get_entity_context`), `reasons` (named
signals summing exactly to `score`, plus zero-weight judgment notes),
`confidence` (graph kinds), and `cohort`/`majority_callee`/`share`/`outliers`
(`convention_outlier`). Nominations rank by `members × tokens`, then finding
ID. For pipeline metrics, see
[Code Divergence Signals](../reference/telemetry/graph-read-safety.md#code-divergence).

### Suppression rules and caveats

Functions below 50 tokens never join a finding. Generated, vendored, and test
files, trivial accessors, and intentional wrapper families (5+ packages) are
excluded by default, with per-rule counts reported in `suppressions`:

- **Content families**: `below_floor`, `generated_file`, `vendored_path`,
  `test_file`, `trivial_accessor`, `wrapper_family`.
- **Wrapper bypass**: `not_wrapper_family`, `wrapper_not_qualified`,
  `wrapper_graph_unavailable`.
- **Convention outlier**: `below_min_cohort`, `outlier_unqualified`,
  `cohort_truncated`, `outlier_graph_unavailable`.
- **Report-only timeouts**: `wrapper_graph_timeout`, `outlier_graph_timeout`
  (degrades with truncation on the report; findings pages keep a loud
  deadline).
- **Drifted pairs**: `no_shingles`, `equality_duplicate`,
  `similarity_below_threshold`, `candidate_budget_exhausted`.

`--include-tests` (`include_tests`) opts test files back in for `exact`,
`renamed`, and `convention_outlier` only (drifted test pairs are dropped at
write time). Because `counts` are post-suppression over the scanned window,
findings pages remain the authoritative per-kind audit trail.

## Read next

- [Connect MCP & Starter Prompts](../mcp/index.md)
- [CLI Reference](../reference/cli-reference.md)
