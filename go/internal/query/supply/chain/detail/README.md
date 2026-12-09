# Supply-Chain Findings Detail Package (`go/internal/query/supply/chain/detail`)

Provides response detail projection (`handles`, `summary`, `full`) and batched
repository-name hydration for `GET /api/v0/supply-chain/impact/findings`.

## Contracts

- `ParseFindingsDetail(raw string) (string, bool)`: accepts `""` (defaults to
  `full`), `handles`, `summary`, or `full`.
- `ProjectFindingResults(results []packet.FindingResult, mode string)`:
  - `full`: returns unmodified `[]packet.FindingResult` with nil omissions.
  - `handles`: emits compact handle rows (~1 KiB/row) with core IDs, repository
    identity, package/CVE/severity/status, and records omitted bulky sections in
    `truth.omissions`.
  - `summary`: keeps handle fields plus compact EPSS, workload/service/env,
    suppression, and remediation summaries while omitting bulky evidence and
    trace arrays, recording omitted sections in `truth.omissions`.
- `HydrateRepositoryNames(ctx, content, results) error`: deduplicates non-empty
  `RepositoryID` values on the returned page, issues one batched
  `ContentStore.MatchRepositoriesByIDs` read, populates `RepositoryName`, and
  returns any wrapped store error for caller observability and `truth.omissions`.
