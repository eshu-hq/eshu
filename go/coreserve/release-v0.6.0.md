# go/coreserve v0.6.0, v0.6.1, and v0.6.2 (tagged)

Historical release notes for `go/coreserve/v0.6.0`, `v0.6.1`, and `v0.6.2`, summarized from [README.md](README.md) to keep the README under the 500-line cap.

## v0.6.0

v0.6.0 adds 4 names (125 in the v0.5.0 tag, 129 here), all from the code-flow read surface below, and changes no v0.5.0 name or signature; the login seam below adds no top-level name. The parent pin moves to `294076df39ba` (`v0.0.0-20261201152459-294076df39ba`), which carries the cfg-summary mount seam and admission (eshu-hq/eshu-api#383, core #11921) that the code-flow read surface (core #11930) aliases, the OIDC and GitHub login client seam (core #11917), and migrations 380 and 381.

- Probe follows the pin: the new pin embeds 406 migration ledger rows. A database behind `294076df39ba` probes incompatible for every operation, including the eleven v0.5.0 ones, so a host that moves to this tag needs core's database at or past that commit first.
- Module closure holds at 1086 packages (`cd go/coreserve && GOWORK=off go list -deps ./... | wc -l`).
- `code.go`: `CodeFlowCfgSummaryDeps`, `MountCodeFlowCfgSummary` (`POST /api/v0/code/flow/cfg-summary`), `NewCodeFlowReader`, and `CodeFlowReadGrants` (schema USAGE plus column SELECT on `ingestion_scopes`, `scope_generations`, and `fact_records`).
- `auth.go`: `AuthWiringDeps.LoginHTTPClient` carries the host client for OIDC and GitHub login egress (nil disables OIDC/GitHub login with 503 and one Warn per enabled family; never falls back to `http.DefaultClient`).

## v0.6.1

v0.6.1 adds no names (129 here) and moves the parent pin to `daa8cadef078` (`v0.0.0-20261201231856-daa8cadef078`), adding migrations 382 through 390 (415 ledger rows).

## v0.6.2

v0.6.2 adds no names (129 here) and moves the parent pin to `8b87ff529ab3` (`v0.0.0-20261202023614-8b87ff529ab3`), carrying the GitHub login state adapter fix (eshu#11968) and adds-only migration 404 (416 ledger rows).
