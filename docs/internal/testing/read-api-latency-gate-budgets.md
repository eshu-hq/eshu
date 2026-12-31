# Read API Latency Gate: Work Budget Tables

The [read API latency gate](read-api-latency-gate.md) sweeps two legs against
one seed and enforces a Postgres work budget table on each:

| Leg | Core flag | Table |
| --- | --- | --- |
| Legacy | `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ=false` | `testdata/benchmarks/read-api-route-work-budgets.txt` |
| Winners | `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ=true` (the default) | `testdata/benchmarks/read-api-route-work-budgets-winners.txt` |

The legacy table guards the explicit opt-out configuration. The winners table
guards the default maintained read model: the two impact aggregate routes read about 64 times
fewer blocks from it (1,605 against the 102,546 the legacy read-time dedup read
on the same seeded corpus), so a table derived from the legacy read cannot guard
it. Since the [#10880](https://github.com/eshu-hq/eshu/issues/10880) PR-C2 write
stop (migration 358) the legacy leg reads an empty impact corpus, so its impact
rows sit at the default floor
([#11644](https://github.com/eshu-hq/eshu/issues/11644)).
`GATE_WORK_BUDGETS` and `GATE_WINNERS_WORK_BUDGETS` override the paths.

Both tables are rendered by `scripts/generate/refresh-read-api-work-budgets.sh`, never by
hand, from at least two work reports per leg taken from two separately seeded
full-corpus runs. A table that was derived from a run is not confirmed by that
run: a third run with the committed tables must exit 0 on both legs.

## Re-rendering a table

Render each table with `--out`, against its own committed copy as the baseline,
so the ratchet runs on every row. The winners rows are far smaller than the legacy
rows by design, so baselining one leg's render on the other leg's table compares
two different read paths and trips a ratchet. Do not pass `--accept-drop` or
`--accept-regression` to get past that. Without `--baseline`, an `--out` render
uses the file it is replacing.

```bash
git show HEAD:testdata/benchmarks/read-api-route-work-budgets.txt > /tmp/baseline-legacy.txt
git show HEAD:testdata/benchmarks/read-api-route-work-budgets-winners.txt > /tmp/baseline-winners.txt
bash scripts/generate/refresh-read-api-work-budgets.sh --baseline /tmp/baseline-legacy.txt \
  --out testdata/benchmarks/read-api-route-work-budgets.txt \
  --note 'leg=legacy commit=<sha> on origin/main <sha>' LEGACY_REPORT.json...
bash scripts/generate/refresh-read-api-work-budgets.sh --baseline /tmp/baseline-winners.txt \
  --out testdata/benchmarks/read-api-route-work-budgets-winners.txt \
  --hold-blks 'GET /api/v0/supply-chain/impact/findings/count=#10880 route V c2954693da' \
  --hold-blks 'GET /api/v0/supply-chain/impact/inventory=#10880 route V c2954693da' \
  --note 'leg=winners commit=<sha> on origin/main <sha>' WINNERS_REPORT.json...
```

Add an `--accept-drop` or `--accept-regression` flag only for a row the ratchet
refuses; the table header and the row's reason column then name it, and an unused
flag prints nothing. The header's first line names the file it was rendered for.

`--hold-blks 'ROUTE=#ISSUE'` keeps a route's committed blocks when the 3x formula
renders above them. The winners impact rows use it: they read exactly 1,605
blocks per request in every run since `c2954693da` (#10880 route V added the
supports readiness probe, the watermark probe, a `jit=off` transaction and a
second scan of the canonical winners table), up from 801. The formula would
render 4,815, which would let the next doubling pass unseen; the hold keeps
2,403, about 1.5x the reading. The hold runs before the ratchet, leaves calls and
rows on the formula and the floor, and exits 3 when the measured maximum exceeds
the committed blocks or the committed blocks sit below the default row, and 2
when the route is absent from the baseline or the reports. A hold the formula
did not need records nothing. A used hold adds a
`# held at the committed blks: ROUTE=reason (committed N, formula M, measured max K)`
header line and a `held at the committed blks` suffix on the row's reason.

## Provenance

Each table's header restates what it was derived from: the sha256 of every input
report, each accept flag used, and notes naming the leg, the commit, and the
corpus. A row accepted past a ratchet also carries its issue in its reason
column.

| | Legacy table | Winners table |
| --- | --- | --- |
| Commit | `ad3c5296cc` (three freshly seeded runs) on `origin/main` `8f0fd7b885` | the same |
| Corpus | 800 scopes, 150,000 nodes per label, 150,000 IaC facts, 2,500,000 shared intents, 20,000 finding facts, 20,000 finding supports, 20,100 SSM host facts (4,000 hosts on 100 scopes) | the same |
| Backend | Neo4j | Neo4j |
| Report sha256 | `8a9c1485ea963195f560e9302ee12f8f077aa3ae6e4ad6e9dc86b94313fd17c1`, `1ef5543cb8f0f30d7d3ca7bc9307eb4a892586ac35d7250a965ab7505259cde6`, `c52e6beae968b7d6347d84be78b10a0f288909ef9470e81c435a32856e9dea13` | `332ae0d83ee5d8276244fca705e10ef3becc4a2b99da7fb8b21abace4e4b3ef6`, `3e35c71dd6be8613b70155ab8b9344bf41640370171dd980d3b55f796f89fd7f`, `a52d40ec30f9944eb744eabbb9285afca2da259a84437dc1ed901fb660e1c606` |
| Accept flags | `--accept-regression` for `cloud/ssm-host-inventory` (#11808) and `repositories/{repo_id}/story` (#11643); `--accept-drop` for both impact routes (#10880 PR-C2 write stop) | `--accept-regression` for the same two routes; `--hold-blks` for both impact routes (#10880 route V) |

The earlier acceptances (the entity row under #8682, the file-search row under
#10607) were flags of earlier renders; this render records the file-search one
in a header note.

## The two content-search rows are a new fixture cohort

[#8682](https://github.com/eshu-hq/eshu/issues/8682) (`29753641d7`, 2026-10-27)
renamed the search seed repositories after the work table was last rendered
(2026-10-20). `MCP search_entity_content` fell from 311,960 to 2,652 blocks
because the pilot now finds its page in the first ordered probe. This is a
fixture change, not a faster query, and the old and new numbers are not a
before and after. The row guards the dense first-probe path only; the
continuation walk is not work-metered by this pilot.

The 2,652 budget was derived from a row that read 396, 400, 642, 884 and 889
blocks across five separately seeded runs, with identical calls and rows. The
cause was the visibility map: the walk's second arm is an Index Only Scan, and
how many heap pages it visited depended on how far autovacuum had got when the
sweep began ([#11224](https://github.com/eshu-hq/eshu/issues/11224); see
[Seed Notes](read-api-latency-gate-seed.md)). The seed now ends with
`VACUUM (ANALYZE)`, and the row reads 157, 158 and 162 blocks in three
separately seeded runs, so its budget was 486 (3 x 162). It now reads 157 and
158 blocks, so the budget is 474 (3 x 158). The 6.6x slack the wide budget
carried is gone.

`MCP search_file_content` rises from 798 to 1,740 blocks. The prefix change does
not affect that route's ordering. Per statement, one request costs 14 calls, 29
rows and 580 blocks: the keyed snippet re-read that
[#10607](https://github.com/eshu-hq/eshu/issues/10607) added (1 call, 10 rows,
297 blocks), the walk (1 call, 12 rows, 128 blocks), the content-index readiness
probes and their nested statements (62, 60, 2, 15 and 15 blocks), the auth token
lookup (1 block), and two read-only transactions (`begin`, `set_config`,
`rollback`). The re-read is 297 of the 314-block growth. The remaining 17 blocks
(the nested lower-trigram `NOT EXISTS` and the state read) are not shown to
come from the 2026-10-20 window.

## What the default row is

The `default` row comes from the largest unnamed route per counter. On this
corpus that is 14 calls (`GET /api/v0/supply-chain/security-alerts/reconciliations/count`,
both legs) and 9 rows (`GET /api/v0/auth/admin/audit/summary`, both legs). Blocks
differ by leg: 17 on the winners leg (`route:supports_identity`) and 10 on the
legacy leg (`GET /api/v0/semantic/documentation-observations`). The rendered
default is 23/51/18 on the winners leg and 23/30/18 on the legacy leg.

`GET /api/v0/documentation/facts` set the default blocks before (36 per request,
default 108). It now reads 108 blocks per request since the SSM seed
([#11808](https://github.com/eshu-hq/eshu/issues/11808)) grew `fact_records`, so
it has its own row (324) and does not triple the default. At 51 and 30 the
default blocks counter is below the ratchet floor (100), so the ratchet does not
cover the default blocks from the next render.

## Rows that moved against the previous render

The previous tables were rendered at `25c35c5c7d`. Against them:

- `cloud/ssm-host-inventory` (7,365 to 35,346 blocks, rows 14 or 12 to 114, both
  legs): the old row measured an empty read, about 3.0 buffers per active scope
  ([#11208](https://github.com/eshu-hq/eshu/issues/11208)). The gate now seeds
  4,000 hosts and 20,100 SSM host facts on 100 of the 800 scopes (#11808), and the
  route reads 11,782 blocks, 4 calls and 57 rows in every run.
- `repositories/{repo_id}/story` calls (197 to 389, both legs): 153 to 307 calls
  and 5,388 to 5,542 rows per request, with blocks flat at about 23,840. Each read
  adds one fenced-reader identity probe
  ([#11643](https://github.com/eshu-hq/eshu/issues/11643)).
- `supply-chain/impact/findings/count` and `supply-chain/impact/inventory` on the
  legacy leg (307,638 to 30 blocks): both read 2 blocks on the empty post-write-stop
  corpus and render at the default floor (#10880 PR-C2, #11644). On the winners leg
  they stay at 2,403 by `--hold-blks`.
- `repositories` (108 to 78 blocks) and every named row at the default floor
  (capabilities, the two collector-readiness rows, graph/entities,
  semantic-extraction, container-images identities count): the cause is the
  default row, by the script's floor rule.
- `freshness/generations` reads 20,417 blocks per request (19,899 at the previous
  render), against 30,953 in the five runs before the seed vacuum. That is
  consistent with fewer heap fetches once the visibility map is set; the plan was
  not checked, so it is a theory.

## Named rows added for this gate

- `GET /api/v0/supply-chain/impact/inventory` joins `findings/count` as a named
  row on both legs, so neither leg's impact read sets the default row.
- `GET /api/v0/cloud/ssm-host-inventory` is named on both legs with its own row
  (see above).
- `GET /api/v0/documentation/facts` is named on both legs so its 108 blocks do not
  set the default blocks.
- Six winners-leg coverage requests have rows on the winners table only:
  `route:winners` (16 calls, about 820 blocks), `route:winners_supplement` (21
  calls, about 1,623 blocks), `route:supports_image`, `route:supports_grant`,
  `route:supports_finding_id` and `route:supports_selector` (16 to 19 calls,
  about 44 to 74 blocks). Unnamed, their calls and blocks would set the winners
  default row. The legacy leg does not request them.

## Not measured here

The gate stands in, permanently, for the infra read model backfill that the
reducer has owned since [#11210](https://github.com/eshu-hq/eshu/pull/11210): a
real reducer cannot run on the seeded corpus (see
[Seed Notes](read-api-latency-gate-seed.md)), so its infra route numbers describe
an install that holds the marker. The reducer-level proof is a live test in
`go/cmd/reducer` ([#11226](https://github.com/eshu-hq/eshu/issues/11226)).
