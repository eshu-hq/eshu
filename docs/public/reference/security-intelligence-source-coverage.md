# Security Intelligence Source Coverage and Provider Alert Parity

This page extends [Security Intelligence](security-intelligence.md) with repository dependency coverage, advisory-source provenance and latency budgets, derived advisory planning, and provider security-alert parity. Across all surfaces, Eshu maintains one truth model across local CLI, hosted API, MCP, and future service use, rendering stable scanner artifacts from reducer-owned readiness and findings.

## Repository Dependency Coverage

The generated file-by-file matrix lives in [Dependency and Lockfile Coverage](dependency-coverage.md) (`go/internal/parser/json/dependency_coverage.go`). Key reducer rules:

- **Admitted ecosystems:** npm (`package.json`, `package-lock.json`, Yarn classic/Berry `yarn.lock`, pnpm `pnpm-lock.yaml` v6+; Yarn/pnpm carry canonical `package_manager: "npm"` and `package_manager_flavor`), Composer (`composer.json`, `composer.lock`), RubyGems (`Gemfile`, `Gemfile.lock`), NuGet (`.csproj`, `packages.lock.json`), Cargo (`Cargo.toml`, `Cargo.lock`), Go (`go.mod`; `go.sum` is checksum-only missing evidence), Maven (`pom.xml`), Gradle (`build.gradle[.kts]`), PyPI (`requirements.txt`, `pyproject.toml`, `Pipfile[.lock]`, `poetry.lock`; PEP 503 normalized), Swift (`Package.resolved` remote version pins only), and Hex (`mix.exs`, `mix.lock` literal registry deps; git deps stay provenance-only).
- **Scope & non-registry gaps:** Manifest rows (`package.json`, `composer.json`, etc.) remain range-only until paired with exact lockfiles or SBOMs; Yarn Berry non-npm protocols (`patch:`), Bundler git/path gems, and pip/Poetry/Pipenv `vcs_dependency`/`path_dependency`/`url_dependency`/`editable_dependency` rows surface as unsupported target evidence (`dependency_source`) rather than clean scans, except `central_version_declaration` rows (pip constraints, NuGet central pins). Graduating a parser file from gap to covered requires updating the matrix, covered-fixture guard, and reducer test in the same PR.

## Advisory Sources, Provenance, and Latency Budgets

Eshu collects OSV, FIRST EPSS, CISA KEV, NVD CVE API 2.0, opt-in GHSA rolling windows (`derive_ghsa_rolling_windows` with host-minted token on `eshu-collector-vulnerability-intelligence`), and bounded CVE List v5 (`cve_list`, explicit owned CVE IDs only, <= 1 req/s, <= 100 CVEs/claim; no whole-corpus mirroring). GitLab Advisory Database is intentionally not collected (Terms bar copying/automated access).

Attributions:
- **CVE List v5:** Copyright (c) 1999-2026, The MITRE Corporation. CVE List v5 content is used per the [CVE Program Terms of Use](https://www.cve.org/Legal/TermsOfUse).
- **FIRST EPSS:** EPSS scores are provided by FIRST (Forum of Incident Response and Security Teams, Inc.), https://www.first.org/epss.

### Multi-Source Selection and Matching

Each source emits `vulnerability.*` facts (`source_confidence=reported`) with source-namespaced keys so observations coexist. Reducers consolidate into one finding per `(cve_id, package_id)` anchor while preserving `provenance` (`selected_severity_*`, `selected_fixed_version_source`, `selected_range_source`, `alternate_severities[]`, `fixed_version_branches[]`, `advisory_sources[]`, `advisory_retraction`; withdrawn advisories never win):

- **OS packages** (`rpm`, `deb`, `apk`, `rhel`, `debian`, `ubuntu`, `alpine`, `rocky`, `alma`, `wolfi`, `chainguard`, etc.): matching vendor advisory outranks GHSA, OSV, CVE List, and NVD. RPM rows require distro, version, arch, repo class, and matching `vendor_advisory_source`.
- **Language ecosystems:** GHSA > OSV (`GHSA-`/`PYSEC-`/`GO-`/`RUSTSEC-`/`MAL-` classified by upstream prefix) > CVE List > NVD. Severity picks reported CVSS score > vector-derived score (`derived_from_vector`) > label.
- **Version matchers:** Semver/OSV events for npm, Cargo, Go, Pub, Hex, Swift (`SwiftURL` normalized); PEP 440 for PyPI; Composer constraints; RubyGems requirements; NuGet semver; Maven bracket/comparator ranges; RPM EVR; exact DPKG/APK fixed-version checks. Malformed versions/ranges, unsupported operators, and Composer branch aliases fail closed as `possibly_affected`.
- **OSV distro release lines:** Debian/Ubuntu/Alpine OSV advisories join `vulnerability.os_package` on `pkg:<type>/<vendor>/<name>` (binary vs. source name mismatches like `libssl3`/`openssl` do not join yet). Until release-line tags are read by the reducer, OSV OS rows yield `possibly_affected` (`os_release_unverified`/`os_release_ambiguous`) or `not_affected_known_fixed` for untagged rows; once tagged, evaluation is strictly per host release line (`os_release_not_in_advisory` when the host line is unlisted; `Ubuntu:Pro:*` never matches base lines). Fleet-wide passes emit one finding per `(image_digest, release_line, installed_version)`. Negated NVD CPE matches never produce affected verdicts.
- **Read surfaces:** `GET /api/v0/supply-chain/advisories/evidence` (`list_advisory_evidence`) exposes source-only advisory evidence (repo/service/workload scopes seed from reducer-owned findings, never provider alerts). `GET /api/v0/supply-chain/impact/explain` (`explain_supply_chain_impact`) hydrates only one finding's `evidence_fact_ids` and returns `outcome: no_finding` or `ambiguous_scope` when appropriate.

### Publish-to-Finding Latency Budgets

Measures upstream publish instant (`record.Published` / `published` / `PublishedAt` / `DatePublished`) to set-once durable reducer first-seen stamp (`publish_source`; canonical CVE re-keying `GHSA-* -> CVE-*` inherits earliest alias stamp). Excludes pre-`2026-12-01T00:00:00Z` backfill, missing/inverted timestamps, and `not_affected_known_fixed` findings as the counted `known-fixed` exclusion (`impact_status <> 'not_affected_known_fixed'` in benchmark reads via `ClassifyPublishCohortSampleWithImpactStatus`; retroactive edits with `modified_at - published_at > 24h` are excluded via `ClassifyPublishCohortSampleWithModified`). Sufficient cohort floor: `n >= 100`, `>= 10` distinct CVEs, `>= 2` publish days (thinner reads return `insufficient_cohort`; unknown sources fail closed to `observe_only`; p99/max stay report-only):

| Source | Tier | Budget (`go/internal/reducer/supplychain/core/publish_latency_budget.go`) |
| --- | --- | --- |
| `osv` | Approved regression ceiling | `p50 <= 2h`, `p95 <= 48h` |
| `ghsa` | Provisional (non-retroactive cohort, not a freshness promise) | `p50 <= 24h`, `p95 <= 7d`, excluding `modified_at - published_at > 24h` and `known-fixed`, clean cohort `published_at >= 2026-12-22T00:00:00Z`; promotion to Approved requires sufficient cohort + maintainer sign-off. |
| `nvd`, `cve_list` | Observe-only (no numeric ceiling) | Reported only (NVD winner credit applies only on product/CPE paths). |

### Derived Advisory Target Planning

With `derive_from_owned_packages.enabled=true`, the coordinator derives exact-version OSV `/v1/querybatch` targets across npm, PyPI (lockfiles), Go, Maven/Gradle, NuGet, Composer, RubyGems, Cargo, Pub, Hex, and Swift `Package.resolved`. Range-only manifests, aliases, VCS/path deps, branch refs, and budget overflows are recorded as aggregate skipped-target entries on `workflow_runs.requested_scope_set`. OS-package and SBOM advisory derivation remain separate from the Git dependency planner.

## Provider Alert Parity (`eshu-collector-security-alerts`)

Hosted Dependabot alert collection (`security_alert.repository_alert`) supports `scope: "repository"` (`GET /repos/{owner}/{repo}/dependabot/alerts`) and `scope: "org"` (`GET /orgs/{org}/dependabot/alerts`, split into per-repo facts). Both enforce `allowed_repositories`, HTTPS on `api_base_url`, `token_env` or `github_app`, cross-host next-link rejection, and bounded pagination (`repository_alert_limit`, `max_pages`).

### Org-Scope Fan-Out, Sharding, and Retirement

- **Per-repo fan-out on truncation:** When an org read hits `max_pages` (at most `max_pages * 100` alerts), the collector reads allowlisted org repos sequentially (up to 100/claim), merging under the same stable keys. Rate limits stop fan-out (`org_repository_read_rate_limited`); `not_found` and 403 `Dependabot alerts are disabled for this repository.` continue (`org_repository_read_failed` / `org_repository_alerts_disabled`; repository-scope targets map disabled 403 to terminal `not_found`); other 4xx/5xx stop fan-out (`org_repository_fanout_stopped`). Excess repos record `org_repository_fanout_cap_reached`.
- **Resumable cursor:** `fanout_start_repository`, `fanout_next_repository`, and `fanout_lap_repository` in `security_alert_target_read_states` advance past failing repos across claims (closing the lap at the tail; cursor read failures fail retryably as `read_fanout_cursor`).
- **Sharding (> 100 repos):** Coordinator deterministically shards > 100 same-org repos via a 32-bit hash trie into `<scope_id>#shard-<bits>` scopes (configured `scope_id` must not contain `#shard-`). Scoped tokens granted base `scope_id` match `<granted>#shard-<bits>`. Upgrade collector and API before coordinator (version/config skew logs `security_alert.target_sharded_coordinator_skew`). Budget `scan_interval >= max_pages * (K + N) * 3600 / hourly_limit`.
- **Retirement and shrinks:** Removed/renamed/re-sharded scopes get a `<scope_id>#retire` claim fulfilled directly by the extension host (`TrustedDeletion`, `freshness_hint = 'security_alert_retired:v1'`, up to 1,024/scan), purging reconciliation and code/secret scanning current tables. Healthy complete reads set `trusted_deletion=true` so legitimate alert drops commit; truncated/partial reads withhold it to preserve prior generations.
- **Org read state:** `security_alert_target_read_states` and `security_alert_unread_repositories` cascade from `scope_generations`; unread repos answer `coverage.state=target_incomplete`, `truth.level=derived`, `truth.freshness.state=fresh` with the specific `org_repository_*` reason.

### Reconciliation Statuses and Empty-Answer Rules

`security_alert_reconciliation` keeps provider state and Eshu impact state separate (`matched` — picking the most severe finding across multi-version manifests so a fixed copy never hides an affected one — `unmatched`, `stale`, `dismissed`/`fixed`, `provider_only`, `unsupported`, `ambiguous`). Reads require a repository, provider, package, CVE, or GHSA anchor.

On empty list/count/first-inventory pages, the API inspects collector state (1 s deadline; timeout/error serves `target_incomplete` + `collector_state_unavailable` + `readiness_unavailable`, never `5xx`):

| Collector state | `coverage.state` | `coverage.reasons` | `truth.level` / `freshness` |
| --- | --- | --- | --- |
| No enabled `security_alert` instance | `not_configured` | `collector_not_configured` | `fallback` / `unavailable` |
| Target does not cover repo / unmapped slug | `not_configured` | `repository_outside_target_set` | `fallback` / `unavailable` |
| Component-hosted satellite with unknown target membership | `not_configured` | `host_scope_membership_unknown` | `fallback` / `unavailable` |
| Scoped token with zero grants (no collector read) | `not_configured` | `no_authorized_repositories` | `fallback` / `unavailable` |
| No projected generation covering repo yet | `target_incomplete` | `no_committed_generation` | `derived` / `building` |
| Terminal fetch failure (no prior / after prior generation) | `target_incomplete` | `terminal_fetch_failure:<class>` | `fallback`/`unavailable` or `derived`/`stale` |
| Projected, unread by org fan-out or page-capped | `target_incomplete` | `org_repository_*` or `provider_open_alert_page_limit_reached` | `derived` / `fresh` |
| Projected generation covering repo, no later terminal failure | `complete` | *(absent)* | `exact` / `fresh` |

Each generation hashes `security_alert_target_set` into `scope_generations.payload` so allowlist changes always commit a fresh generation. Operator-local `eshu vuln-scan provider-parity` compares provider alerts against Eshu findings and emits aggregate counts and mismatch classes only (never raw repo/package names, alert URLs, or payloads).

## Acceptance Gates

Security intelligence readiness requires passing source-fact, reducer-readiness, API/MCP scope, provider-parity, remote Compose, Kubernetes, and performance gates aggregated by `scripts/security_intelligence_release_gate.sh` ([Security Intelligence Release Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/security-intelligence-release-gate.md)).
