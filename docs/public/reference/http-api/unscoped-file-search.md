# Unscoped file search

`POST /api/v0/content/files/search` and the MCP tool `search_file_content`
answer a file-content substring search. The pattern is matched literally:
`%`, `_`, and `\` are ordinary characters, not wildcards or regular expression
syntax. When the request names no repository
(`repo_id` / `repo_ids`) and the caller's token does not restrict repositories,
the search spans every indexed repository and runs inside a work budget. A
search with a repository filter is unchanged.

## Why it is budgeted

PostgreSQL cannot bound a substring search over a whole corpus. The planner
prices the pattern from a histogram of values of at most 1 KB, so one `ANALYZE`
can flip the same pattern between a 9 ms ordered walk and a 3 s trigram bitmap;
and a common token's cost is the byte mass of the files the trigram index
returns, not the number of matches. Eshu bounds the work it issues instead of
trusting the plan.

## What the server does

One call is one read-only snapshot transaction:

1. `eshu_require_content_substring_indexes_ready()` first. Not ready answers
   `503` as before.
2. A **probe** of 200 rows in `repo_id, relative_path` order. Its timeout is
   the remaining budget.
3. **Continuation** steps of 500 rows, capped at 0.55 x the budget (1100 ms at
   the default). When the probe found zero matches and the pattern carries a
   three-character alphanumeric trigram, `content_files` skips Phase 1
   continuation and jumps straight to the trigram tail instead of
   detoasting ordered windows. Otherwise common tokens whose matches sit a few
   thousand rows deep in key order are answered here, without the tail. Each
   step's timeout is the room left in the cap, so a window that holds one
   large file completes when the cap can pay for it.
4. A **trigram tail** with a timeout of `min(remaining, 0.5 x budget)`. If less
   than the floor (375 ms at the default) remains, the tail is skipped.
5. **Continuation** with the rest of the budget (`continuation_after_tail`).
   When step 3 ran and spent the 0.55 x continuation cap, a cancelled 0.5 x tail
   leaves too little budget at the default ratios for another step, so this
   phase issues no statement; when step 3 was skipped on an empty probe with a
   trigram pattern, the remaining budget after a cancelled tail (~0.5 x budget)
   continues walking in key order until the budget expires.

## Optional modes: `group_by="repo_id"` and `order="unordered"`

When deterministic file-row order and cursor resume are not needed, callers on
`POST /api/v0/content/files/search` (and `search_file_content`) can select two
bounded modes:

- **`group_by="repo_id"`** aggregates matching file counts per repository
  (`groups` with `repo_id`, best-effort `repo_name` from `ingestion_scopes`,
  and `match_count`) ordered by `match_count DESC, repo_id ASC`, omitting
  `results`. Unscoped queries run inside the work budget with
  `enable_indexscan = off` on `content_files_content_lower_trgm_idx` and require
  at least one 3-character alphanumeric trigram (400 `invalid_argument`
  otherwise); scoped queries run one SQL statement (`groupedScopedSQL`) without
  a trigram requirement. Unscoped replies always carry `documents_not_searched`
  (`0` / `"exact"` on completion, `-1` / `"unknown"` on budget timeout); scoped
  replies omit both fields. Refused with `cursor`, `order="unordered"`, or
  `rank_cursor`.
- **`order="unordered"`** runs one bounded trigram-first `content_files` scan
  with no `ORDER BY` when the search is unscoped and the pattern has a trigram
  (returning `order="unordered"`, `documents_not_searched = 0` / `"exact"`
  when exhausted, `-1` / `"unknown"` with `truth.level = "partial"` when
  stopped at `limit+1` without counting remaining rows, or `partial` on
  timeout). Non-trigram patterns delegate safely to the ordered walk with
  `partial.cursor` cleared. Scoped requests execute the ordered scoped path
  and emit `order="ordered"` instead of `"unordered"`. Refused with `cursor`
  or `offset > 0`.

A window shorter than its size means the key space ended, so the answer is
complete. The page is the first `limit` matches in key order after `offset`
matches; the server reads `offset + limit + 1` matches to set `truncated`.

The budget is `ESHU_CONTENT_SEARCH_BUDGET_MS` (default 2000, accepted
100..10000; see [Environment Variable Reference](../env-registry/api-and-auth.md#api)). Every
internal timeout scales with it.

For one unscoped file search, set `budget_ms` in the HTTP request body or
`search_file_content` MCP arguments to an integer from 100 through 10000.
Omitting it uses the configured server budget. An explicit zero, out-of-range
value, or `budget_ms` on a search scoped by a repository selector or token
answers 400. The reported `partial.budget_ms` is the budget used for that call.

## Partial results

If the budget ends first, the answer is **HTTP 200**, never an error:

```json
{
  "data": {
    "results": [{"repo_id": "...", "relative_path": "..."}],
    "count": 1, "limit": 50, "offset": 0,
    "truncated": true,
    "documents_not_searched": 139369,
    "documents_not_searched_state": "partial",
    "partial": {
      "reason": "candidate_budget_exceeded",
      "rows_scanned_in_order": 7700,
      "rows_matched": 1,
      "cursor": {"repo_id": "...", "relative_path": "..."},
      "budget_ms": 2000, "elapsed_ms": 1985, "overrun_ms": 0,
      "progressed": true,
      "hint": "add repo_id (repo_ids in the MCP tool) to scope the search"
    }
  },
  "truth": {"level": "partial", "truncated": true, "reason": "candidate_budget_exceeded"}
}
```

- `results` is an ordered prefix of the exact answer. `truncated` is always
  true with `partial`.
- `documents_not_searched` rides on every unscoped file answer: the documents
  no completed statement read. On a partial ordered page it is the rows
  strictly after the resume cursor, so an unread document is named by count
  instead of skipped silently; on an exact page (including exact unscoped
  `group_by="repo_id"` and exhausted `order="unordered"`) it is zero. `-1`
  means the remaining count is unknown, never zero (count statement cancelled,
  grouped/unordered budget timeout, or `order="unordered"` stopped early at
  `limit+1` without counting remaining matches).
- `documents_not_searched_state` labels that integer in-band: `exact` when it
  is `0`, `partial` when it is positive, `unknown` when it is `-1`. It rides
  alongside the integer on a counted answer (the walk only emits 0, positive
  counts, and -1). The empty-access response carries neither field. Scoped
  file searches carry neither field (a scoped search is exact by contract
  and never counts), and neither does the entity route
  ([Unscoped entity search](unscoped-entity-search.md)); absence there means
  "no count was taken", never `exact`.
- `truth.level` is `partial`: weaker than `derived`, stronger than `fallback`.
  A page with a nonzero `documents_not_searched` is never exact.
- `reason` is `budget_exceeded_on_large_document` when `overrun_ms` is above
  100: one candidate's recheck (the stored lowercase copy scan and the
  decompression) cannot be interrupted, so a cancelled statement can run past
  its timeout. It is `pattern_has_no_trigram` when the pattern has no
  three-character alphanumeric run (for example `db_`): the trigram tail
  cannot run as a bounded bitmap scan, so the search skips it and spends the
  whole budget in key order. Otherwise it is `candidate_budget_exceeded`. The recheck reads
  a stored lowercase copy (`content_lower`) with `LIKE` instead of a per-row
  `ILIKE`: on the measured corpus one 53 MB document rechecks in about 80 ms
  warm instead of about 530 ms, so common terms whose tail used to die on that
  document now finish inside the budget (issue
  [#7975](https://github.com/eshu-hq/eshu/issues/7975)).
- The call can exceed `budget_ms` by `overrun_ms`; the server reports it
  instead of promising a hard wall bound.

## Resuming

Send `partial.cursor` back as the `cursor` request field and
`offset = max(0, offset - partial.rows_matched)`. The next call reads strictly
after the cursor, so pages have no gap and no duplicate. A cursor on a request
that has a repository filter is refused with `400`. A cursor that carries
`start_line` or `entity_id` is an entity search cursor and is refused with
`400`: the file search resumes from `repo_id` and `relative_path` only, so it
would silently resume from the whole file. Adding `repo_id` turns a partial
into an exact answer. The entity search takes its own four-key cursor on the
same rule; see [Unscoped entity search](unscoped-entity-search.md).

`partial.progressed` says whether the call advanced the cursor. When it is
`false` the call scanned no rows inside its budget (the first window after the
cursor costs more than the whole budget, for example because it holds very
large documents), `cursor` is the cursor you sent (empty on a
first call) and `rows_matched` is `0`, so resuming repeats the identical
request and will not progress. Do not retry it unchanged: scope the search with
`repo_id`, raise `budget_ms` for another unscoped request within 100..10000,
or stop. An operator can also raise `ESHU_CONTENT_SEARCH_BUDGET_MS` at startup.
In any case bound a resume loop (for example a fixed number of resumes) rather than looping until
`partial` disappears; the `hint` then names the next step.

## Operator signals

See [Unscoped Content Search Signals](../telemetry/unscoped-file-search.md): the
`eshu_dp_content_search_unscoped_total{table,outcome}` counter, the tail-cancel
counter, the elapsed and overrun histograms, the `search.*` span attributes,
and one log line per partial. The search pattern is never recorded.
