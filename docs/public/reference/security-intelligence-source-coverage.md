# Security Intelligence Source Coverage

This page extends [Security Intelligence](security-intelligence.md) with
dependency evidence, advisory-source provenance, provider-alert parity, API/MCP
contracts, CLI behavior, and acceptance gates.

## Repository Dependency Coverage

Vulnerability impact requires repository dependency evidence. The full coverage
matrix of which package-manager manifests and lockfiles produce
`content_entity` dependency facts today, which are still gaps, and the
safety rule that missing evidence is neither safe nor affected, lives in
[Dependency And Lockfile Coverage](dependency-coverage.md). That page is
generated from `go/internal/parser/json/dependency_coverage.go`; the matrix
test guards stop a parser change from drifting away from the documented
contract.

For the supply-chain impact reducer, the practical implications are:

- npm `package.json` and `package-lock.json`, Yarn classic and Yarn Berry
  `yarn.lock`, pnpm `pnpm-lock.yaml` (v6+), PHP Composer `composer.json`
  and `composer.lock`, Ruby Bundler `Gemfile` / `Gemfile.lock`, NuGet
  `.csproj` PackageReference and `packages.lock.json`, Rust Cargo
  `Cargo.toml` and `Cargo.lock`, Go `go.mod`, Maven `pom.xml`, Gradle
  `build.gradle` / `build.gradle.kts`, and PyPI `requirements.txt` /
  `pyproject.toml` / `Pipfile` / `Pipfile.lock` / `poetry.lock`, and Swift
  Package Manager `Package.resolved` produce repository consumption decisions
  when joined to package-registry identity. Swift rows are exact lockfile-only
  evidence from remote source-control pins; branch, revision-only, local, and
  path pins stay out of precise vulnerability impact.
  Hex `mix.exs` and `mix.lock` also produce repository consumption decisions
  for literal registry dependencies, including `hex:` package overrides and
  private organization namespaces from Mix manifest entries, while Mix git
  dependencies stay provenance-only and fail closed. These dependency rows are
  admitted only when joined to package-registry identity. Yarn and pnpm lockfile
  rows keep the canonical npm ecosystem
  (`package_manager: "npm"`) so the consumption reducer and the
  owned-package SQL filter both match them as npm evidence, and they
  surface the actual package manager tool as `package_manager_flavor:
  "yarn"` or `"pnpm"` for operators and readiness reads. package.json
  rows preserve runtime/dev/optional/peer manifest scope but remain
  range-only evidence until paired with exact lockfile or SBOM evidence.
  package-lock rows carry exact installed versions plus npm-recorded
  runtime/dev/optional/peer scope. pnpm lockfiles preserve importer-side
  runtime/dev/optional/peer scope. Yarn lockfiles preserve exact versions
  and dependency chains but do not carry importer scope on their own, so
  Yarn runtime/dev/optional/peer scope needs paired manifest evidence.
  Unsupported Yarn Berry non-npm protocols such as `patch:` remain
  audit-only `unsupported_dependency` rows and are not admitted as
  precise consumption truth. Composer
  lockfile rows carry exact installed versions and a `lockfile: true`
  flag, so the reducer reports `direct_dependency: null` rather than
  guessing directness when no manifest range was also observed. Bundler
  git/path sources are preserved as ambiguous source evidence and are
  not admitted as public RubyGems registry consumption. NuGet lockfile
  rows carry exact resolved versions plus dependency path/directness
  when the lockfile proves the chain, while `.csproj` rows preserve
  requested versions, MSBuild property partial evidence, and
  PrivateAssets dev/test signals. Go `go.sum` remains checksum-only
  evidence and does not by itself prove the currently selected module
  version, so the consumption reducer treats it as missing evidence
  until paired with a `go.mod` require. JVM coverage emits
  `groupId:artifactId` dependency rows from Maven and Gradle manifests
  so impact reads no longer fall back to registry-side evidence alone.
  PyPI identity is normalized via PEP 503 so requirements that use mixed
  case, underscores, or dots still join with PyPI advisory ecosystems.
- Cargo manifests preserve direct dependency ranges, dev/build/runtime
  scope, workspace-inherited dependency rows, target-specific dependency
  sections, and renamed package identity. Cargo lockfiles preserve exact
  crate versions and dependency paths only when the lockfile root graph
  proves reachability.
- Files that remain in the gap state, such as `go.sum`, have no
  repository-side dependency parser yet, so their impact reads must
  surface the missing-evidence reason instead of returning
  `ready_zero_findings`.
- VCS, path, URL, and editable dependency entries, including pip
  `-e ./path`, `git+...` URLs, Poetry `{ path = ... }` / `{ git = ... }`,
  and Pipenv `{git=...}`, surface with a non-`dependency` `config_kind`
  (`vcs_dependency`, `path_dependency`, `url_dependency`,
  `editable_dependency`) so the reducer cannot mis-admit unresolved
  provenance as a PyPI registry version. Supply-chain readiness reports these
  rows as `dependency_source` unsupported target evidence with stable reason
  codes such as `vcs_dependency_unsupported` or `path_dependency_unsupported`,
  so a repository with only local or source-control dependencies never looks
  clean. URL/VCS/path rows count as unsupported EXCEPT rows flagged
  `central_version_declaration` (pip constraints files, NuGet central pins),
  which declare versions centrally and never count toward the gap.
- When a parser graduates a file from gap to covered, the matrix MUST be
  updated in the same PR, the covered-fixture guard MUST grow a row, and a
  reducer test MUST prove the new evidence path can produce a consumption
  decision.

## Advisory Source Coverage

Eshu collects advisory source truth from OSV, FIRST EPSS, CISA KEV, and NVD CVE
API 2.0. The GitLab Advisory Database is not collected: its Terms (sections
4(f) and 5(f)) bar copying or storing the content and bar automated access by
other tools, so Eshu keeps no parser, fixture, or registry entry for it
(owner decision 2026-11-15, superseding #9992). GitHub Advisory Database (`ghsa`) targets admit reviewed and malware advisories only, and are off by default. GHSA rolling is activatable for production truth via `derive_ghsa_rolling_windows` with a host-minted token since the S6 1-hour tokened QA run went green (owner-accepted shortened soak; see amended activation criteria in the window-scope decision) (QA-run [#10465](https://github.com/eshu-hq/eshu/issues/10465), [S6 record](https://github.com/eshu-hq/eshu/issues/10465#issuecomment-6788316515)) — satellite [eshu-collector-vulnerability-intelligence#75](https://github.com/eshu-hq/eshu-collector-vulnerability-intelligence/issues/75), core [#10464](https://github.com/eshu-hq/eshu/issues/10464), tracked from [#10037](https://github.com/eshu-hq/eshu/issues/10037): core admits the target only as a rolling anchor, so a production coordinator configuration must enable the section on any `ghsa` target. Readiness reads accept a `ghsa` target, and the extracted satellite (`eshu-hq/eshu-collector-vulnerability-intelligence`) dispatches the `ghsa` source since v0.1.10. Core admits a `ghsa` target only as a rolling anchor under `derive_ghsa_rolling_windows` and refuses it otherwise ([#10516](https://github.com/eshu-hq/eshu/issues/10516)); activation rides the green #10465 S6 evidence. CVE List v5 (`cve_list`) targets collect explicit owned CVE IDs only (at most one request per second, at most 100 CVE IDs per claim); whole-corpus mirroring is out of scope ([#9880](https://github.com/eshu-hq/eshu/issues/9880)). CVE List snapshots and this page carry the required attribution: Copyright (c) 1999-2026, The MITRE Corporation. CVE List v5 content is used per the [CVE Program Terms of Use](https://www.cve.org/Legal/TermsOfUse). FIRST EPSS snapshots and this page carry FIRST's requested attribution: EPSS scores are provided by FIRST (Forum of Incident Response and Security Teams, Inc.), https://www.first.org/epss. Each source is
normalized into the shared `vulnerability.*` fact contract with
`source_confidence=reported` and a source-namespaced stable fact key, so
observations of `CVE-2026-0001` from different sources coexist rather than
overwriting each other. Reducers join
across sources at admission time and may detect cross-source disagreement on
range, severity, or fixed version.

Cache and freshness lifecycle for advisory snapshots is owned by the shared
source interface in [#603](https://github.com/eshu-hq/eshu/issues/603).

## Advisory Publish Latency

Publish-to-finding latency measures the time from an upstream advisory's own
publish instant to the finding's durable reducer first-seen stamp, per source
(#11031 criterion 6). The publish instant is the advisory publisher's clock:
OSV `record.Published`, NVD `published` (never `lastModified`), GHSA
`advisory.PublishedAt`, and CVE List `CVEMetadata.DatePublished`. The
first-seen stamp is set once per stable finding key at the earliest durable
reducer write and never moves on rewrite, rescore, re-key, or retraction
revival. Canonical CVE re-keying
([#13106](https://github.com/eshu-hq/eshu/issues/13106), `GHSA-*` -> `CVE-*`)
and delayed CVE assignment do move the stable finding key, so the first
canonical claim inherits the earliest durable alias stamp — instant and
publish source together — instead of stamping the re-key time as first-seen
([#13212](https://github.com/eshu-hq/eshu/issues/13212)). Samples published
before the steady-state start (`T0 = 2026-12-01T00:00:00Z`) are backfill and
excluded from every cohort, as are findings with no stamp, an empty or
unparseable publish instant, or a publish instant after first-seen.
Findings with `impact_status = 'not_affected_known_fixed'` are also excluded
from every source cohort as the counted `known-fixed` exclusion
(`impact_status <> 'not_affected_known_fixed'` in QA reads, via
`ClassifyPublishCohortSampleWithImpactStatus`): they measure remediation
coverage, not publish-to-finding latency, while their first-seen stamps stay
durable for remediation reads.

The `ghsa` budget judges the non-retroactive per-finding cohort: samples
whose upstream edit lands more than 24 hours after publish
(`modified_at - published_at > 24h`) are excluded through
`ClassifyPublishCohortSampleWithModified`, because they measure the
publisher's edit rather than publish-to-finding latency.

A `modified_at` exactly 24 hours after `published_at`, and a missing or
unparseable `modified_at`, remain judged, so a sample is never excluded on a
timestamp that does not parse.

[#13212](https://github.com/eshu-hq/eshu/issues/13212) resolved with zero
active ingest-to-finding pipeline defects across the 12 non-retroactive
GHSA CVEs, in a 2+9+1 classification. Two CVEs (`CVE-2026-137201`,
`CVE-2026-140097`) were the one-time
[#13106](https://github.com/eshu-hq/eshu/issues/13106) canonical CVE
re-keying cutover (`2026-12-21T14:27:38.776196Z`); earlier `GHSA-*` stamps
already existed at `1.54h` and `2.41h`. Nine CVEs were a cross-source
`osv` -> `ghsa` credit split plus late-appearing dependencies and post-fix
upgrades: the fast `80-95%` majority stamped in `49 min-4.5h` under
set-once `osv`, and only `1-16` late stragglers per CVE stamped under
`ghsa`. One CVE (`CVE-2026-85393`) was a multi-GHSA-advisory boundary
artifact at `24.83h`, within the `7d` ceiling. Alias-to-CVE first-seen
stamp inheritance and the cohort-wide `known-fixed` exclusion above prevent
future CVE re-keys and remediation upgrades from adding noise to that tail.

The cohort key is the stamp's set-once `publish_source`
(`supply_chain_impact_finding_first_seen.publish_source`), never the
winner's current provenance array. Set-once preservation is intentional:
never restamp or pool across sources.

`ghsa` stays provisional (`p50 <= 24h`, `p95 <= 7d`) on the
non-retroactive cohort, not a user-facing freshness promise. The clean
post-cutover cohort is non-retroactive, non-`known-fixed` GHSA-stamped
findings with `published_at >= 2026-12-22T00:00:00Z`. It is re-ratified on
the first post-cutover QA cohort read meeting the sufficiency floors
(`n >= 100`, `>= 10` distinct CVEs, `>= 2` publish days), with no fixed
observation soak; promotion to Approved requires a separate arbiter ruling
on that read.

The Dec 1 per-finding non-retroactive breach (`p95 = 211.87h`, `n = 4,134`,
`144` CVEs, `12` publish days; `214.57h` at
[#13186](https://github.com/eshu-hq/eshu/issues/13186)) is retired as
artifact-explained: re-keying plus straggler skew on late-appearing
dependencies and post-fix upgrades. Report-only per-CVE first-finding
latency across all sources is `p50 = 2.61h`, `p95 = 17.31h`. The early
`2026-12-22` clean read is `n = 221`, `10` CVEs, `1` publish day, so
`insufficient_cohort` (`p50 = 1.10h`, `p95 = 1.39h`).

Observe-only sources (and unknown sources) always return `observe_only`
regardless of cohort size, never `pass`, `breach`, or `insufficient_cohort`.
For approved and provisional sources, a cohort judges its source budget only
when it holds at least 100 samples across at least 10 distinct CVEs and at
least 2 publish days; a thinner cohort reads `insufficient_cohort`, never pass
or breach. These budgets are QA cohort regression ceilings judged on a QA
cohort read. There is no runtime lag metric or alert yet, and p99 and max stay
report-only for every source.

| Source | Tier | Budget |
| --- | --- | --- |
| `osv` | Approved regression ceiling | `p50 <= 2h`, `p95 <= 48h` |
| `ghsa` | Provisional per-finding baseline on the non-retroactive cohort, not a user-facing freshness promise | `p50 <= 24h`, `p95 <= 7d`, excluding retroactive edits with `modified_at - published_at > 24h` ([#13186](https://github.com/eshu-hq/eshu/issues/13186)) and `not_affected_known_fixed` findings (`known-fixed`); canonical CVE re-keys preserve prior alias first-seen stamps ([#13212](https://github.com/eshu-hq/eshu/issues/13212), 2+9+1 classification); clean cohort `published_at >= 2026-12-22T00:00:00Z` by set-once `publish_source`; re-ratify on the first sufficient post-cutover QA read (`n >= 100`, `>= 10` CVEs, `>= 2` publish days), with promotion to Approved only under a separate arbiter ruling |
| `nvd` | Observe-only, no numeric ceiling approved | Lags observed and reported only ([#13187](https://github.com/eshu-hq/eshu/issues/13187)) |
| `cve_list` | Observe-only, no numeric ceiling approved | Lags observed and reported only ([#13188](https://github.com/eshu-hq/eshu/issues/13188)) |

Unknown sources fail closed to observe-only: no numeric ceiling, never a pass
verdict. The Go budget constants live in
`go/internal/reducer/supplychain/core/publish_latency_budget.go` next to the
`ClassifyPublishCohortSample` exclusions in `first_seen.go`.

NVD carries a structural cohort limit on top of its observe-only tier: NVD
emits no `vulnerability.affected_package` and ranks below GHSA, OSV, and CVE
List on language ecosystems by design, so winner-level
`selected_publish_source = 'nvd'` credit exists only on the product/CPE path
(and when higher-ranked observations lack a parseable publish instant). The
publish triple (`AdvisoryPublishedAt`, `AdvisoryUpdatedAt`,
`AdvisoryPublishSource`) always comes from one observation. `nvd` remains
observe-only with no numeric ceiling.

## Advisory Provenance

Reducer admission consolidates multi-source advisory observations into one
finding per `(cve_id, package_id)` anchor while preserving per-source
provenance. The selected severity, fixed-version, and vulnerable-range source
are recorded alongside every alternate severity and every source-reported
fixed-version branch. Withdrawn advisories never win selection but remain
visible as observations so operators can see why a source was excluded.

Selection rules:

- For OS package classes (`rpm`, `deb`, `apk`, `rhel`, `redhat`, `debian`,
  `ubuntu`, `alpine`, `amazonlinux`, `suse`, `opensuse`, `wolfi`,
  `chainguard`, `oracle`, `rocky`, `alma`, `centos`), the matching vendor
  advisory outranks GHSA, OSV, CVE List, and NVD because vendor backports change
  applicability. RPM-family installed package evidence must include distro,
  distro version, arch, repository class, and a matching
  `vendor_advisory_source`; third-party or ambiguous vendor-origin rows remain
  source warnings and do not join as vendor-applicable impact truth.
- For language ecosystems (npm, PyPI, Go, Maven, Crates.io, RubyGems,
  Composer, Pub, Hex, Swift, NuGet), GHSA outranks OSV-via-OSV,
  PYSEC-via-OSV, RUSTSEC-via-OSV, GO-via-OSV, CVE List, and NVD. A CVE that
  NVD has not scored shows severity from the CNA; a scored tie keeps NVD as an alternate.
  The reducer has version matchers for npm, PyPI, Cargo, Go, Pub, Hex, Swift,
  NuGet, Maven, RubyGems, and Composer; vendor-backed RPM-family, Debian/dpkg,
  and Alpine/APK facts use the OS package priority above. A matcher alone does
  not prove a finding: package identity, dependency evidence, advisory
  ingestion, and readback still have to join for that ecosystem. Missing or
  unsupported evidence remains visible rather than counting as clean.
- An OSV record whose advisory id begins with `GHSA-`, `PYSEC-`, `GO-`,
  `RUSTSEC-`, or `MAL-` is classified by that upstream prefix, so a GHSA
  collected through OSV still ranks as a GHSA observation.
- Severity is selected in three tiers: a reported CVSS score, a score derived
  from the vector (`derived_from_vector`), then a label (bucket only). The NVD
  product path takes the best tier, then rank; the ranked row keeps identity.

The `provenance` block on `GET /api/v0/supply-chain/impact/findings` and the
MCP `list_supply_chain_impact_findings` tool carries:
`selected_severity_source`, `selected_severity_score`, `selected_severity_vector`,
`selected_severity_label`, `selected_severity_score_source` (only for a derived
score), `selected_fixed_version_source`, `selected_range_source`,
`alternate_severities[]` (`score_source` when derived), `fixed_version_branches[]`,
and `advisory_sources[]` (with `source`, `advisory_id`, `source_updated_at`,
`withdrawn_at`, `status`, and `replaced_by`), plus `advisory_retraction` when every
source rejected or withdrew the CVE. Raw advisory bodies are not returned. The OSV collector also writes a directed `upstream` list on the `vulnerability.cve` payload (the CVEs a distro record repackages); it is raw collector evidence, never an alias or correlation anchor, and no reducer or API field reads it yet (#9954).

Source-only advisory evidence is exposed separately through
`GET /api/v0/supply-chain/advisories/evidence` and the MCP
`list_advisory_evidence` tool. That route groups active GHSA, CVE/NVD, OSV,
FIRST EPSS, CISA KEV, CWE, affected-package,
affected-product/CPE, range, fixed-version, withdrawn, reference, and
source-disagreement evidence under one canonical advisory identity without
publishing a supply-chain impact finding or implying repository, image,
workload, deployment, or reachability impact.
Repository, service, and workload scoped advisory-evidence requests first
select active reducer-owned impact findings for that scope, then read the
matching advisory source facts by the finding's CVE, advisory, and package
anchors. Provider-alert-only evidence is not used as an advisory-evidence seed.

`GET /api/v0/supply-chain/impact/explain` and the MCP
`explain_supply_chain_impact` tool use the same reducer-owned finding facts
but return one explanation at a time. Callers must provide `finding_id` or an
advisory/CVE plus package, repository, image digest/ref, workload, or service
anchor. The route
hydrates only the finding's `evidence_fact_ids`, returns advisory/source,
component/version, vulnerable-range, fixed-version, dependency-chain,
manifest/SBOM/image/workload/service/environment/provider-alert anchors when
those facts exist, includes an `impact_path` with present and missing hops, and
reports `outcome: no_finding` with readiness when a bounded scope has no
finding or `outcome: ambiguous_scope` when the scope matches multiple reducer
findings. It does not infer reachability or deployment truth from provider
alerts, image tags, workload names, service names, environment names, or
repository names.

Version and range matching is reducer-owned and ecosystem-aware. The supported
matchers are npm, Cargo, Go modules, Pub, Hex, and Swift semver over OSV-style
event ranges and comparator ranges; PyPI PEP 440 versions and
specifier sets including epochs, local versions, compatible releases,
exclusions, and prereleases; Composer constraints for exact, comparator, caret,
tilde, wildcard, stability-flagged, and OR branches; RubyGems exact,
comparator, and pessimistic requirements including prerelease segments; NuGet
semantic versions from exact lockfile or pinned manifest evidence; Maven
version/range ordering for Maven bracket and comparator ranges; RPM EVR
ordering for vendor-backed RPM-family OS package facts; and exact DPKG/APK
fixed-version checks where the distro package identity is explicit. Swift
support is exact `Package.resolved` evidence only; OSV `SwiftURL` records use a
Git URL as the source package name; Eshu normalizes that URL to the shared
Swift Package Manager identity and can also use a `PACKAGE` reference as a
fallback for source records that only publish a short package name. Pub support
requires hosted `pub.dev` parser evidence and exact `pubspec.lock` versions for
precise findings; manifest ranges remain partial evidence. RubyGems matching
uses the same reducer-owned exact-version gate as other precise lockfile
ecosystems: git/path Bundler dependencies remain ambiguous source evidence and
are not admitted as public RubyGems registry versions. SBOM versions match only for supported package ecosystems when the installed version matches the advisory.
Missing, conflicting, malformed, or outside-range versions remain `possibly_affected` despite image attachment (range events are read in version order for every ecosystem, so a range listed out of order still contains the same versions, #9865), except that an npm version outside every range and at or above a release line's `fixed` event is `not_affected_known_fixed` even when the advisory names several lines (#9854; last_affected-only, below-every-introduced, and advisories that also list non-SEMVER or unsorted ranges stay `possibly_affected`); product/CPE paths are separate. An OSV Debian, Ubuntu, or Alpine advisory joins an installed `vulnerability.os_package` row on `pkg:<type>/<vendor>/<name>` with the advisory purl's qualifiers dropped (#9848). The join is by binary package name, and these advisories name the source package, so `libssl3`/`openssl`, `libc6`/`glibc`, and `libcurl4`/`curl` do not join yet (#9859). The advisory's ranges come from several releases. The collector now tags each OS range with the release lines that listed it (#9806), but the reducer reads the tag only after the factschema pin that declares it ships, so today an OSV OS fact never yields `affected_exact`, from a range or from its exact-version list. A range that contains the installed version, or a `versions` list that names it, with no range fixed at or below it gives `possibly_affected` / `os_release_unverified`; either one plus a range fixed at or below it gives `possibly_affected` / `os_release_ambiguous` (both: missing evidence the advisory release line); no containing range and a fix at or below the version gives `not_affected_known_fixed`; that last answer is retained for untagged facts only. Once the tag is read, a fact whose ranges all carry one is decided on the installed row's own release line (Debian by major, Alpine and Ubuntu by major.minor): a version below that line's fix is `affected_exact`. When the advisory lists no range for the host's line, the answer is `possibly_affected` / `os_release_not_in_advisory` (missing evidence: the advisory does not list the installed release), never exact and never known fixed even when the host sits above every listed fix; versions are not comparable across release lines, and ESM pockets (`Ubuntu:Pro:*`) are distinct tags that never match the base line. A fact with any untagged range keeps the untagged rules. The first patched version shown for an unmatched host is blank. When several sources publish one package id and the fact source order picks has no anchor, a fact of the group that joins the installed row names and decides the finding, and a fact with a blank ecosystem that joins the row beside a fact that cannot is decided by the facts that join in the same way, so a fact that cannot join offers no fix and decides no verdict (a group whose joined rows are mixed, with and without an installed version, splits by row: a row with a version is decided this way, and a row with none keeps the whole-group read it has today); an installed row that no fact can join counts as `no_joinable_representative` (#9990). Without an SBOM, the fleet-wide pass reports one finding per image digest and installed version (#9858, #10057), so a digest that holds a version below the fix and one at it gets a finding for each. Rows no scanner analysis resolves to a digest report one finding per release line and installed version, so each host line gets its own verdict in any row order; hosts on one line at one version share a finding that cites one of their rows (#9984). The same rule applies to the unattached digests and digest-less rows beside an attached SBOM subject: each unattached digest gets its own findings, one per release line and installed version it holds. A purl with no distro qualifier cannot tell two lines apart, so their findings merge when their verdicts agree, and when their reasons differ the merged finding keeps the lesser reason and both missing-evidence lists. It is not labeled an SBOM version conflict, because no SBOM was read. The per-target scan path reports each target. A CPE match whose NVD configuration or node is negated never produces an affected result, because negation inverts the claim. When one CPE repeats across configurations of a CVE, the collector keeps it negated only if every occurrence is negated. NVD AND/OR operators are kept but change no result: facts carry no node id, so the reducer cannot rebuild AND groups.
Findings preserve `observed_version`,
`requested_range`, the advisory vulnerable range (`vulnerable_range`),
`fixed_version`, malformed or unsupported state, and `match_reason` as separate
truth fields instead of collapsing them into severity or reachability.
Unsupported ecosystems do not produce clean impact findings; readiness surfaces
them as `unsupported_targets[]` with `reason=unsupported_ecosystem` when the
bounded scope has observed dependency evidence. Malformed installed versions,
malformed advisory ranges, unsupported operators, Composer branch aliases, and
`dev-*` branch evidence still fail closed as `possibly_affected` with explicit
missing-evidence reasons instead of being treated as affected or safely fixed.

## Derived Advisory Target Planning

The workflow coordinator can derive bounded OSV package-version targets from
active owned dependency facts when `vulnerability_intelligence`
`derive_from_owned_packages.enabled=true`. Derivation is exact-version only.
It admits npm lockfile evidence, PyPI lockfile evidence from Pipfile.lock and
poetry.lock, Go module versions that remain usable Go module versions such as
`v0.17.0`, resolved Maven and Gradle coordinates, NuGet
`packages.lock.json`, Composer lockfile rows, Bundler lockfile rows, Cargo.lock
rows, Pub lockfile rows, Hex lockfile rows, and Swift `Package.resolved` remote
version pins with a usable source URL. The coordinator keeps canonical Eshu
ecosystems in workflow scope IDs and batches package-version queries into OSV
`/v1/querybatch` work items when the encoded scope remains inside the workflow
tuple limit.

Range-only manifests, aliases, workspace references, VCS/path/local
dependencies, branch refs, malformed versions, missing package names, and Swift
rows without a source URL stay out of exact advisory
collection. They are reported in `workflow_runs.requested_scope_set` as
aggregate skipped-target entries with stable reason codes and one ecosystem per
entry, without package names or versions. Budget exhaustion uses the same
skipped-target shape so representative proofs can show what was left out
without widening admitted work.

OS package and SBOM/component evidence is not promoted by this owned Git
dependency planner. Those target families need a separate source reader over
`vulnerability.os_package` and `sbom.component` facts so the planner can prove
package ecosystem, installed version, subject attachment, and vendor/source
context before issuing advisory queries.

## Provider Alert Parity Gate

Provider security-alert collection, reconciliation statuses, private parity proof,
and aggregate-safe validation output are documented in
[Security Intelligence Provider Alert Parity](security-intelligence-provider-alert-parity.md).

## API And MCP Contract

Bounded security intelligence API and MCP read contracts are documented in
[Security Intelligence API And MCP Contract](security-intelligence-api-mcp-contract.md).

## CLI Contract

The local vulnerability scan command and export contracts are documented in
[Security Intelligence CLI Contract](security-intelligence-cli-contract.md).

## Acceptance Gates

Security intelligence work is ready only when applicable source-fact,
reducer-readiness, API/MCP scope, private provider-parity, remote Compose,
Kubernetes, and performance gates pass. The release-cut gate that ties these
proofs together is [Security Intelligence Release Gate](security-intelligence-release-gate.md).
`scripts/security_intelligence_release_gate.sh` aggregates commit, image,
backend, schema, fixture, API readback, remote Compose, and rollout snapshots
into one evidence document before an image cut is accepted.
