# core

The supplychain family: supply-chain impact correlation plus vulnerability
suppression (issue #6061).

## Ownership

This package owns the join from vulnerability-intelligence facts to impacted
repositories and workloads: it reads CVE, affected package/product, OS
package, EPSS, KEV, and suppression facts, package-registry and
manifest/lockfile dependency evidence, SBOM, container-image identity, and
SSM host platform evidence, repository facts, CI run correlation output, and provider security
alerts, and writes reducer-derived supply-chain impact findings plus
suppression decisions. The reducer runtime drives `SupplyChainImpactHandler`
through the default domain catalog; `go/cmd/reducer` wires the Postgres
writer. Query surfaces read the durable facts; they never import this
package.

A CPE match whose NVD configuration or node is negated is not indexed and never
produces an affected result: negation inverts the claim and facts carry no node
id, so the reducer does not evaluate it. The NVD collector emits a match negated
only when every occurrence is, so order does not matter. The operators are
decoded but change no result. Each pass reports the excluded count as
`Result.SubSignals["negated_affected_products_excluded"]` (0 when none; per
pass, no CVE id, includes matches that would not have produced a finding). The NVD product path reads the newest copy before matching (#10735): one winner per (source, advisory id) by greatest `modified_at` (unzoned NVD stamps read as UTC), then live over retracted, then greater fact id; the winner plus the copies it beats only on fact id admit their scopes, and a product is kept only when its own scope and generation holds an admitted copy (orphans drop; equal-stamp ties keep every tied copy's products so no hash decides the set). The elected copy supplies the representative and the severity; the finding id does not move. An unreadable CVE key or a truncated load keeps every product. Each pass reports the dropped count as `Result.SubSignals["products_dropped_by_newest_copy"]` (0 when none; per pass, no CVE id, includes matches that would not have produced a finding). A widely shared product-criteria value can walk every vulnerability that names it and leave the scope partial (#11087). The provenance bound keeps two criteria hops: criteria of components the pass owns (its own scope, or a document attached to a digest its own scope holds) drive both probes; seed-CVE product criteria drive the component probe only (`SeedProductCriteria`); the rest are suppressed and counted. Each pass reports `criteria_bound_*` sub-signals (zeros when off); a nil `CriteriaExpansionBound` is the rollback. Rules and proofs: #11087. The package path carries a parallel provenance bound (#11097): owned consumer/anchor/suppression packages (plus own-scope OS-class affected packages for 1-hop distro sibling consolidation) stay on `PackageIDs`/`PURLs` and drive all probes; seeded non-exempt affected packages move to `SeedPackageIDs`/`SeedPURLs` and drive consumer/anchor/suppression probes only (excluded from `affected_package_package_id`, `affected_package_purl`, and `foreign_key_guard`); transitive and foreign-consumer packages are suppressed and counted. Each pass reports `package_bound_*` sub-signals (zeros when off); a nil `PackageExpansionBound` is the independent one-line rollback. Rules and proofs: `docs/internal/design/11097-package-expansion-bound.md`. On the product path (#11098), `componentMatchesAffectedProduct` preserves the legacy exact-text `EqualFold` match when no version bounds are present and evaluates CPE 2.3 `(part, vendor, product)` identity, tail-attribute compatibility (`*`, `-`, concrete), and NVD `version_start_*`/`version_end_*` bounds with a deterministic fail-closed comparator (`compareCPEVersion`). Owned `sbom.component` rows carrying a concrete version emit version-wildcarded CPE 2.3 probes alongside their exact CPE; wildcard `vulnerability.affected_product` rows loaded via those probes widen Round-2 `CVEIDs`/`AdvisoryIDs` only when already seeded/own-scope/exact-matched or when non-negated, vulnerable, and in-range for an owned component, while unbounded wildcards (`*`/`-` without bounds) fail closed against versioned components. `matchingSBOMProductImpactPaths` emits one finding per distinct matching `(subject_digest, repository_id, observed_version)` path rather than stopping at the first component. Each pass reports `product_range_wildcard_probes`, `product_range_filtered_cves`, and `product_range_unbounded_wildcards_skipped` sub-signals (zeros included). In the reverse NVD-to-SBOM arrival order (`#11743`, Candidate 2b), `PostgresSupplyChainImpactWriter` diffs own-scope `vulnerability.affected_product` rows against the newest prior admitted generation with cleared fan-out debt (`runAffectedProductDiff`), unioning added, modified, or removed CVE ids into `ChangedCVEIDs`, `IdentityChangedCVEIDs`, `AffectedProductCVEIDs`, and `fanout_owed` (with zero diff on unchanged rescans) so retracted/narrowed products reopen existing finding holders via `FindHolderScopes` while `fanOutHolders` queries `SBOMProductHolderReader.FindSBOMProductHolderCandidates` over canonical CPE 2.3 `(part:vendor:product)` keys for changed own-scope non-unbounded vulnerable `affected_product` rows (backed by partial expression index `fact_records_sbom_component_cpe_product_idx`, migration 374), filters candidates in Go with `componentMatchesAffectedProduct` and `componentProbesReachAffectedProduct`, reopens matching SBOM scopes with an unbounded one-hop sentinel stamp (`["*"]`), and persists overflow SBOM holders past the 256-holder cap in `fanout_sbom_remaining` alongside `fanout_remaining` so continuation claims preserve sentinel prefiltering and reopen semantics; passes report `fanout_sbom_product_keys` and `fanout_sbom_product_holders` (zeros included). Rules and proofs: `docs/internal/design/11098-product-version-range-matching.md`.

For package advisories, an attached SBOM image path preserves package and
image evidence while the ecosystem matcher decides version truth. In-range
versions (range events read in version order, #9865) are `affected_exact`; known fixed versions, and for npm a version past
a release line's Fixed event (#9854, rule (#9854)),
remain `not_affected_known_fixed`; missing, malformed, conflicting, or other
outside-range versions remain `possibly_affected`. Each consuming repository classifies its
own manifest finding: one (CVE, package) pair yields one finding per repository with consumption evidence and per distinct observed version that repository installs (#11113, `splitRepositoryConsumptionByVersion`: a fixed row no longer hides a vulnerable one by load order; a repository whose rows name no version keeps one finding, and a row with no version beside versioned rows adds none; a provider security alert does the same over its manifest's rows, #11121, `appendSecurityAlertVersionFindings`, and an existing finding suppresses only the alert finding for its own version, a versionless alert row keeping the any-version rule),
and the lockfile/installed-version preference only picks the representative row within one version (preferred rows first, then fact id, so the pick does not depend on load order);
each finding keeps `observed_version` in its winners key, so a multi-version repository holds one winners row per version, and the pass counts such groups in the `multi_version_repository_groups` sub-signal;
a preferred lockfile row never drops another repository's consumer (#9725). A manifest row with no
observed version and only an `==`-pinned requirement stays `possibly_affected`
with reason `range_only_manifest`: the pin is a requirement, not
installed-version proof, so it never claims `affected_exact`. OS distribution advisories (#9848) join an installed `os_package` row by `purlPackageKey`, which drops the advisory purl's qualifiers, subpath and version so it meets the installed `packageIDFromPURL` key; the installed key and the migration-153 index expression are unchanged. A merged OSV OS fact holds every release's range, so unless its ranges name their release lines it never yields `affected_exact` (`osAffectedFactCarriesReleaseEvidence`: release evidence is `ReleaseLine` set and nothing else, so a vendor-sourced fact has it only after the join verified its line; a vendor fact's exact-version list that names the installed version is read before every OSV range and the single-fix shortcut and gives `affected_exact` (#9929; the match is on the exact version string, and only after `selectOSVendorFactLine` verified that the fact's purl `distro` qualifier names the host's own release line, read through `osAdvisoryPURLReleaseLine` and the same `osHostReleaseLine` table (#9945): a vendor fact for another release is marked unlisted with its fix and list cleared, so it holds the host at `os_release_not_in_advisory` at most and is counted `vendor_line_mismatch`; one whose line cannot be read, or whose host line is unknown, carries no release evidence, loses its fixed versions, reads `possibly_affected` / `os_release_unverified` for a list or range that names the host and never `affected_exact` or `not_affected_known_fixed`, and is counted `vendor_line_unknown`; a non-OSV OS fact from any other source takes the same unknown arm even beside a verified vendor fact, and so does an rpm exact-version list (the host-line table has no rpm row, so `evaluateRPMVersionMatch` reads it `possibly_affected` / `os_release_unverified` too); the authorized-scan conflict pass keeps a vendor branch only when it is the host vendor's own fact and its line is the host's, and an OS SBOM component with no installed row runs the same check with an unknown host line); an unreadable vendor list entry never counts as a match but keeps the shortcuts from claiming known fixed, so it reads `possibly_affected` / `malformed_advisory_range`): a range that contains the version with no range fixed at or below it is `possibly_affected` with reason `os_release_unverified`, a contains-and-fixed disagreement is `possibly_affected` with reason `os_release_ambiguous`, and a fix at or below the version with no containing range is `not_affected_known_fixed`. The converter tags each OS range with the release lines that listed it (`releases`, #9806; `osv_release.go`), and `selectOSAdvisoryRelease` narrows a fully tagged fact to the installed row's line (`osHostReleaseLine`, pinned to the converter's key by one shared vector table) before the finding reads ranges and fixes: on a listed line the host's own range decides, so a version below its fix is `affected_exact` and the exact-version list is dropped; the boundary also blanks an unlisted fact's fixed versions, so neither the matcher shortcut nor the remediation branches can name another line's fix. On a tagged fact that lists no range for the host's line the answer is `possibly_affected` / `os_release_not_in_advisory`, never exact and never known fixed even above every listed fix. A fact with any untagged range keeps the untagged rules. The typed decode fills `AffectedRange.Releases` from the rc.13 pin, so fully tagged facts report `release_matched`/`release_unlisted` (untagged only when a range carries no tag). The join is by binary package name or, since #9859, by the installed row's source package name, and the fleet-wide pass classifies each image subject digest on its own (#9858): rows sharing the digest their sibling scanner analysis resolves classify once per (release line, installed version) the digest holds through the manifest fanout (#10057; a digest below a fix no longer reads known fixed by row order; measurements in (#10057)), a digest holding one version on one release line still yields its one finding, and rows no analysis resolves classify once per (release line, installed version) through the same fanout (#9984; measurements in (#9984)). The first of them used to decide one finding for every host, so a fleet on two lines reported one host with a verdict that depended on row order. The SBOM branch's base (digest-less rows and digests no attached SBOM names) goes through the same fleet pass, so each unattached digest is its own group and the cost is linear in them. Coalesce labels two findings of one writer identity as `sbom_component_version_conflict` only when an SBOM component was read for one of them (`findingHasSBOMComponentPath`); two digest-less lines whose purl has no distro qualifier merge keeping the lesser reason. Each pass counts OS advisory facts joined and not joined, once per index it evaluates (the fleet-wide index and each authorized scan target's), in `eshu_dp_supply_chain_impact_os_advisory_joins_total{source,outcome}` and the `os_advisories_considered` and `os_advisories_joined` sub-signals; each joined fact also reports its strongest release result over every row it joins (#10056) (`release_matched`, `release_unlisted`, `release_untagged`, `host_release_unknown`, `vendor_source`, `vendor_line_mismatch`, `vendor_line_unknown`) in `eshu_dp_supply_chain_impact_os_advisory_release_selections_total{source,result}` and the `os_advisories_release_*` and `os_advisories_vendor_line_*` sub-signals; findings whose advisory carries tags but none for the host's line count in `eshu_dp_supply_chain_impact_os_release_not_in_advisory_total{source}` and the `os_release_not_in_advisory` sub-signal. One fact names a (CVE, package id) group, `representativeAffectedPackage`, by an order-independent rank: a group that agrees on the ecosystem keeps its table, and a group that disagrees ranks under the vendor class its package identity names, so the vendor fact wins in every fact order (#10034); when the group has no SBOM path and no consuming repository, `withJoinableOSRepresentative` (`representative_join.go`) keeps only the facts of the group that join and marks the one that names the finding, so a fact that cannot join offers no fix and decides no verdict there (#9990). It does so when that fact joins no installed row, and when it joins with a blank ecosystem, a version on every row it joins, and a fact beside it that joins nothing. A blank group whose joined rows are mixed, with and without a version, first splits by row (`splitDirectBlankGroupByRowVersion`): the versioned rows take that rule and a row with no installed version keeps the whole-group read it has at the base (9990-f6). An SBOM path and a consumer are the anchors that keep a group's representative and its bytes, and so does a spelled ecosystem that joins or a group whose facts all join, because their rows exist at the base. Among facts that join, the choice ranks under the vendor of the row each one joins, then source, then fact id. A blank-ecosystem or `os` fact reads its version family from the joined row's package manager (#10034 item 2), never from a purl of a fact that cannot join; with no joined row the group's OS purls must agree or the verdict stays `unsupported_ecosystem`. A joined row whose fact carries no purl still yields a finding: the row's family compares it, and with no readable release line the verdict is `possibly_affected` / `os_release_unverified`. `amazon` is a spelling of the amazonlinux vendor class (#10034 item 4): the join gate, the version matchers, the deciding comparator, and the remediation family all read it as rpm, so an "amazon"-ecosystem fact joins an rpm row of that vendor and reads the rpm verdict. An emitted finding that reads `unsupported_ecosystem` for an OS-shaped group keeps the generic matcher token and names the closed vendor label whose matcher is missing, the same label the representative outcome counts under. Each OS-shaped group counts once per index in `eshu_dp_supply_chain_impact_os_representative_joins_total{source,outcome}` and the `os_representatives_*` sub-signals, and `no_joinable_representative` names rows that no fact of the group can join. `no_joinable_identity` names a group whose identity can meet no row at all (#10034 item 3): an os:// package id with no purl, or a fact naming neither, against purl-keyed rows. A distro OSV record (Debian `DEBIAN-CVE-*`/`DSA-*`/`DLA-*`, Ubuntu `UBUNTU-CVE-*`/`USN-*`, Alpine `ALPINE-CVE-*`, and any record that carries one) names the CVEs it covers only in the typed `upstream` list, so `groupOSAdvisoriesByUpstream` (`os_advisory_upstream_group.go`, #9914) runs once after the batch is indexed and files the record's cve observation and its affected_package facts under every `CVE-*` id in that list (case and whitespace folded; `DEBIAN-CVE-*` and `UBUNTU-CVE-*` entries are not keys). The join is on `AdvisoryID`, so a record whose alias shares a `cve_id` with an unrelated record never carries that record's packages, and a record with no advisory id fails closed as `ungrouped`. One installed package then reads one finding per CVE, and `cve_id` is the CVE. An OS-class finding's `advisory_id`, fix and range come from the live record whose range holds the installed version, highest fix first (`decidingObservation`, `osHoldingFacts`); with no holder the first observation in selection order that supplied an affected_package fact and is not retracted names it, where among records of one source one whose fact lists the host's release line (a vendor fact once verified) outranks an untagged or unverified one, which outranks one that lists other lines only (`releaseTier` in `provenance_selection.go`), then the `AdvisoryID` order. A scored NVD or GHSA record in the group supplies the score without renaming the finding, so `finding_id` does not depend on what the pass loaded; every other ecosystem keeps the scored-source rule (#9693). A retracted record neither decides nor names a group that has a live record for the same package (`liveAdvisoryPackages`, before any classify call): its fact ids stay in `evidence_fact_ids` and its status in `advisory_sources`, and a wholly retracted group keeps its verdict and `AdvisoryRetraction` (#9695), judged for an OS-class finding over the records listing its package (`recordsListingThePackage`). A fact with no anchor on the index changes no finding: when only retracted facts have one, the finding is the retracted record's, retraction shown (`onlyRetractedRecordsAnchor`). The pass marks what it copies (`UpstreamCopy`): a group whose packages are all copies still emits its NVD product findings, reading only the native cve observations, and a group with a natively keyed package still skips them. The derived conflict gate reads the same index, so it sees exactly what the primary path grouped. A record with no usable CVE key keeps its own group and finding identity; the producer's `cve_id` and the stored facts never change; a bulletin naming N CVEs yields N findings per package, each carrying the bulletin's two fact ids. The #9781 evidence budget charges loaded envelopes and retained payload bytes, never these index copies or the findings they produce (see os_advisory_upstream_group_bench_test.go); there is no fan-out cap, because a cap would hide findings. The pass counts examined records in `eshu_dp_supply_chain_impact_os_advisory_upstream_groups_total{source,result}` (`grouped`, `ungrouped`) and the `os_advisories_grouped` and `os_advisories_ungrouped` sub-signals; the join census counts each fact once however many CVEs it was filed under. The finding identity (`finding_id`, winners key, `cve_id` filters, `cve_id`-scoped suppressions) moves once for every grouped OS finding. The per-target indexes of the authorized derived pass apply the same grouping but are not counted in the grouping counter. The pass reads what the load brought, so the load filter asks for the CVEs an `upstream` list names on its own field, `UpstreamCVEIDs`: they load the CVE's `vulnerability.known_exploited` and `vulnerability.epss_score` facts and the suppressions scoped to it, never its `vulnerability.cve`, `affected_package` or `affected_product` facts. An OS finding therefore takes severity only from the record that decided it until that widening is measured (#9994; a scored record the pass loaded for another reason still supplies the score), and a KEV, EPSS or suppression fact for a CVE a loaded record names stays off `CVEIDs`, because promoting it would load the excluded kinds next round. The arm a CVE takes depends on the loaded set, not on the order facts arrive or which fact triggered the pass: a CVE with any loaded CVE-keyed fact takes the full arm, and a CVE named only by an upstream list takes the signal arm. On this code no production path puts a distro record and a native record for its CVE in one pass (deb and apk package ids and purls match no NVD or GHSA row, and a KEV, EPSS or suppression pass cannot reach a distro record), so an OS finding's severity is the same from every pass; that comes from reading the code and is not checked on QA data. A suppression scoped by `cve_id` alone applies when each holding scope next runs; scope by `advisory_id` for an immediate effect (#10019).

Manifest read filter (#9286): the impact handler asks Postgres for manifest
dependency rows with an exact `entity_name = ANY(names)` match, so the name set
must contain the form the manifest stores. For Maven and Gradle that is the
case-preserved `group:artifact` coordinate. An OSV Maven advisory names its
package as the bare artifact id, a slash purl path, and a package ID whose path
starts with the registry's `maven2` segment, so the filter derives the
coordinate from the purl and from the package ID with the registry path removed
(`packageidentity.ManifestEntityNameCandidates`,
`payloadcore.PackageNameFromPackageID`). Without it no manifest row loaded, the
finding had no repository anchor, and the owned-anchor gate dropped it. A
different group with the same artifact does not match. The name set is a read
prefilter only; the consumption-key join stays the accuracy gate.

Manifest read filter (#9568): manifests store registry case (Newtonsoft.Json,
PyYAML) while the `$2` candidate set is `LowerASCII`-folded, so the exact
`entity_name = ANY($2)` match loads zero mixed-case rows for NuGet, pypi,
rubygems, and composer. A candidate-set fix cannot work from advisory data
alone (OSV pypi names are already normalized lowercase, so the registry case is
unrecoverable there); the read now folds the stored name with
`LOWER(TRIM(entity_name) COLLATE "C")`, byte-identical to Go `LowerASCII`
(non-ASCII letters are kept, so lookalikes still miss, #9584). The `$2` set and
the consumption-key join are unchanged; the key join stays the accuracy gate.
The Maven-family query folds the same way in branch 1 so a mixed batch that
contains a Maven advisory still loads the non-Maven rows, and its branch-2
exclusion folds to match, keeping the branches disjoint.

Alert-derived findings carry the provider's 0–1 EPSS percentage and percentile
when each value is a valid decimal. The collector converts GitHub's numeric
percentage and string percentile into fact strings before this package decodes
them.

The directory stays whole. The `Suppression` field on
`SupplyChainImpactFinding` makes the finding, core, and suppression code one
unit: the suppression functions take the finding type (#6636). A later move,
such as the `supply/chain/impact` leaf in the reducer target tree, must move
all three together.

## EPSS selection

For each CVE, the reducer chooses the latest valid EPSS score date. Equal dates
use observation time, stable fact identity, then payload values for duplicate
identities; undated legacy observations
rank below dated ones. Probability, percentile, score date, optional model
version, and evidence fact ID remain one observation. Invalid dates are
quarantined with the input-invalid signal. KEV remains independent.

## SBOM component decode

`supplyChainSBOMComponentFromEnvelope` decodes `sbom.component` through
`schemadecode.DecodeSBOMComponent` (#12257). A component missing its required
`document_id`, or carrying a wrongly typed field such as a numeric `purl`, is
quarantined per fact by the index build with the input-invalid signal; it
never enters the index with a blank or stringified identity, and valid
siblings in the batch still index. The asset dirty trigger and the criteria
bound skip such a component, because the index build owns its operator
signal.

## Severity derivation

A source that publishes only a CVSS vector or only a severity label used to
leave the finding's bucket at `none`, because the bucket came from
`cvss_score` alone (#9693). The reducer now derives severity per source
observation with `cvss.DeriveSeverity`
(`go/internal/reducer/supplychain/core/cvss`), on the advisory path
(`buildAdvisoryProvenanceObservations`), the NVD product path
(`baseSupplyChainImpactProductFinding`, best-scored row, #10717), and the
provider-alert path (`buildSecurityAlertImpactFinding`). Order of precedence:

1. A source-reported score above zero is used as published.
2. Otherwise a valid CVSS v3.0, v3.1, or v4.0 vector yields the computed base
   score. The finding carries `SeverityScoreSource = derived_from_vector`,
   serialized as `provenance.selected_severity_score_source` (and
   `score_source` on an alternate severity). A reported score carries no
   marker.
3. Otherwise a recognized label sets the bucket only. No score is invented.
   Across sources, selection has three tiers, each in source-priority order:
   a source-reported score first (the pre-#9693 rule, so existing selections
   do not move), then a vector-derived score, then a recognized label. A
   reported score therefore beats a derived one even from a lower-priority
   source, and a lower-priority source with a score still beats a
   higher-priority source with only a label. The losing observations stay as
   alternates, with `score_source` kept on a derived one.
4. Otherwise `none`. A rejected or withdrawn record lends none unless no live one remains.

A malformed or unsupported vector never panics and never produces a score; the
label, if any, decides.

The finding's stored `cvss_score` now holds the derived score, so
`cvssPriorityContribution` awards the CVSS priority contribution to
vector-only findings the same way it does for reported scores. That raises
the priority of OSV findings that carried a vector and no score; it is the
only change to priority scoring. The #9882 exploited tier (`ExploitedTier`, set by `withSupplyChainImpactPriority`) ranks exploited-ness alongside the score and never changes status or missing-evidence truth; proof is the tier fixture, tier-order, and affected_exact-guard tests, with no new metric or span.

The SQL bucket reads `cvss_score` first and falls back to
`provenance.selected_severity_label` only when the score is zero or absent.
Both SQL sites call `cvss.BucketSQL`: the winners recompute
(`supplyChainImpactWinnerSelectSQL`) and the read-time queries
(`impact.severityBucketFactSQL`). A derived score appears only when the
scope's `supply_chain_impact` runs again. A label the alert path already
stored rebuckets at deploy, and the winners table follows on the next
resweep (30 s pause, about 72 s per QA tick). See "Severity convergence" in the
vulnerability-impact HTTP API reference.

## Advisory retraction

A source can say its own record no longer stands: NVD sets `vulnStatus` to
`Rejected`, and OSV sets `withdrawn`. The collectors put that on
`vulnerability.cve` as `status` (and OSV keeps its `withdrawn_at`). The reducer
reads both through `advisoryRetractionCode`, and `retractionFromObservations`
decides per finding.

- **Rule.** A finding retracts only when EVERY source that contributes evidence for it retracted: one observation per `vulnerability.cve` fact, plus one per `affected_package` fact that no CVE fact matched, which reads as its record when that whole record retracted. A source whose CVE fact is missing, cut by a partial load, or quarantined by a failed decode (`unreadableCVEs`) counts as live.
  Copies of one record in several scopes (per-window generations, the active-facts second hop) share their (payload source, advisory id); only the newest counts — greatest `source_updated_at` (empty or unparseable ranks oldest; the read is `parseAdvisoryInstant`, RFC 3339 or the unzoned ISO 8601 seconds value NVD emits, such as `2026-08-11T19:33:44.513`, read as UTC, #10741; a date-only value stays unparseable; the same reader feeds the advisory-age priority contribution, so NVD-sourced findings earn `advisory_age_*`; the GHSA SQL election and eshu-authored timestamps stay strict RFC 3339), a recency tie breaks live-beats-retracted through the closed classifier `advisoryRetractionCode` with the greater fact id only the final tiebreak (#10401) — so an older active copy never blocks a newer withdrawn or Rejected copy's retraction (#10042), and severity, fix, and range read the newest copy (`newestCopyAdvisoryInputs` in `newest_copy.go`, pairing by scope and generation in `matchAffectedForCVE`).
  A rejected CVE with a live GHSA alias, a withdrawn GHSA with a live NVD record, or a live second stream of one logical source (direct GHSA plus OSV-carried) keeps the finding active, and the retracting source still shows under `provenance.advisory_sources[]`.
- **What retracts.** Exactly `rejected` and `withdrawn` (case-insensitive,
  trimmed) or a non-empty `withdrawn_at`. Any other status retracts nothing.
- **What "retract" means here.** The finding stays in the table with
  `suppression_state=advisory_retracted`, hidden from the default view and
  returned with `include_suppressed=true`; the reason and any `replaced_by` ride
  in `suppression.reason` and `provenance.advisory_retraction`. The reducer sets
  it from source evidence alone. An operator suppression is authoritative over
  the operator's risk decision, never over whether the advisory exists: a
  retraction outranks it, and once the source is restored the operator's
  unexpired decision applies again. It is not the writer's tombstone retraction
  (`findings_retracted`), which removes a finding a pass no longer derives. A retracted finding keeps the `priority_score` and `priority_bucket` it computed (never zeroed or capped, so winner selection and paging stay put, #10756); `withSupplyChainImpactPriority` annotates it with a zero-weight `advisory_retracted` contribution (`advisory_retracted` in `priority_reason_codes`) and a `priority_reason` that leads with the retraction. A retracted finding earns no CVSS contribution because a retracted record lends no severity, on the package and the product (CPE) path alike: `severityObservation` first reduces the group to the newest copy per (source, advisory id), so a superseded live copy of a record whose newest copy is Rejected or withdrawn lends nothing, then skips every retracted observation, and a product group with no live observation returns its representative with the score, vector, and label blanked (it keeps `FactID` and every identity field, so the finding id and evidence fact ids do not move), so the score comes from the remaining evidence (eshu-hq/eshu#10764). When a `vulnerability.cve` fact for the CVE is quarantined as unreadable, `retractionFor` returns nil on both paths, so the finding stays active and unannotated while `severityObservation` still blanks severity if every readable record is retracted: consistent across the two paths. That is deliberate (eshu-hq/eshu#10773): the quarantined record's own score is never read, the only readable number comes from a record that says the ID is not a vulnerability, and the finding stays visible and ranked at the same score it takes once the sibling proves retracted. The operator sees the unreadable record through `eshu_dp_reducer_input_invalid_facts_total` and its dead-letter row; the finding itself carries no marker. A pass re-derives to the live sibling's severity, or to a retraction, once the fact is re-collected (a new generation) or the scope is replayed; a decoder fix alone starts no pass.
- **Identity and `status`.** A rejected status never moves `finding_id`,
  `advisory_id`, or the stable fact key: identity selection ignores `status`. A
  withdrawn timestamp still excludes a record from identity selection, as before
  this change, so in a multi-source group restoring a withdrawn record can move
  `advisory_id`. A restored record returns the finding to its pre-retraction
  state in the scope that re-derives: `active`, or hidden for an operator's
  decision when one applies.
- **`replaced_by`.** Reported as supplied and never followed. Neither NVD API
  2.0 nor OSV states a replacement, so it is empty until the CVE List v5
  collector (item 4.1) fills it from `cnaRejectedContainer.replacedBy`.
- **Alerts.** A provider security alert whose CVE group is fully retracted can
  still seed an active finding when no package-path finding exists for that
  repository and package; the alert path does not read the group.
- **Convergence: the holder fan-out.** The winners table keeps one copy per
  canonical key, and another scope may hold its own copy (KEV or EPSS
  enrichment, another advisory source, the operator suppression scope). After
  the writer commit and before the queue acknowledgement, a pass that changed or
  retracted rows reopens the `supply_chain_impact` item of every scope that holds
  an active copy of those CVEs (`fanout.go`, `writer_changed.go`, and the store
  in `storage/postgres/supply_chain_impact_fanout.go`). The reopened pass
  re-derives its copy, so a retraction, or its reversal, reaches each copy once
  that holder's next pass runs. The same edge carries KEV/EPSS refresh (#9878: a changed enrichment generation flips its scope's digests and re-triggers holders; an unchanged one dies at the collector digest hint; the stale window is queue latency plus one holder pass plus one resweep tick). The winners query has no precedence rule. The
  rules (changed rows, holders, one hop, the owed marker, failures), the #9874 git manifest marker branch (`manifest_trigger.go`, `manifest_change.go`: reopens the in-flight non-marker impact scopes and the scopes holding affected-package or repository-alert evidence for the changed packages (#10061: alert scopes are found by the changed keys' repository), in-flight read first, writes no findings, `cause="manifest_dependency"`), the #10019 suppression-only diff (the writer diffs the pass's suppression facts against the newest admitted older generation with cleared debt and unions the changed CVEs into the fan-out set, `cause="suppression"`), the #9740 stamp (the reopen stamps the sorted de-duplicated capped changed-CVE set on `fanout_origin`, `*` above the cap; since #11974 a holder the row read returned is stamped with only the 5-id read chunks that returned it, which cover its held changed ids, while continuation and in-flight holders keep the full set, SBOM-product holders keep the sentinel, the prefilter still reads the full set, and each pass reports the narrowed count as `fanout_stamp_narrowed`; a stamped pass whose derived CVEs are disjoint from the stamp clears its replay flag under a lease-and-stamp fence instead of rerunning, and a lease loss stays an error; the fence and the stamp consume compare the stamp exactly, #11613 `fencing_token` included, because the token is the arrival witness of a change that landed during the pass, and only a pass proven disjoint from the stamped set compares without it, #11757), and the #9779 scoped re-derivation (a one-hop pass whose stamp names a bounded set loads and publishes that set only: evidence filters derive from the stamped envelopes plus the finding-row seeds, the writer upserts and retracts inside the stamp, the sentinel, a set-less stamp, and an owed retry run full; passes count `mode` in `eshu_dp_supply_chain_impact_pass_total`), the #10972 D7 identity gate (`fanout_identity_gate.go`: a pass whose own generation holds no EPSS or KEV fact fans out only for rows whose identity digest, the full digest minus the EPSS and KEV fields, changed; the row write, the dirty capture and the advisory-group enqueue stay on the full digest; dropped ids count as `identity_gated`), and the known limits are in `HOLDER_FANOUT.md`. Holders already pending or retrying whose queued pass covers the change are dropped before the 256 cap by one set read, and the reopen widens the stamp of a queued or flagged holder that is not covered (`fanout_prefilter.go`, [HOLDER_FANOUT_PREFILTER.md](HOLDER_FANOUT_PREFILTER.md), #10972). A capped continuation whose generation is superseded before its next claim still drains: the claim sweep spares fan-out debt and the runtime generation guard follows `IntentCarriesFanOutDebt` (#10060).
- **In-flight cost.** During a burst of N changed passes about every pass claimed before the
  committing pass's load ended is flagged (#10972 D4b, `HOLDER_FANOUT_INFLIGHT.md`), so the burst costs about 2N passes and drains in
  about twice the time; continuous changed arrivals above roughly a third of
  the domain's worker capacity (W=4) are not kept up with until they stop. In the gate's fixture (one unrelated holder whose full pass spans 10 arrivals, one arrival per tick; gate `supply-chain-requeue-budget`, `HOLDER_FANOUT_INFLIGHT.md`) that holder runs at most twice.
  An idle scope and an unchanged rescan cost nothing. Measured (N=24, W=4, 400 ms
  pass): 50 passes in 5.67 s, against 24 in 2.80 s with the read off; the
  capacity ceiling is a model. One scope could rerun back to back (14 reruns in 6 s
  at 150 ms arrivals, measured 2026-11-01 under #9695, before the #9740 stamp, the stamp merge and D4b); no cascade. At 3 AM compare `replay_flagged` with
  `reopened`, `shadow_would_skip` (same work, different label in PR1), `pending_noop`, `prefiltered_pending`, and `stamp_widened` on `eshu_dp_supply_chain_impact_fanout_total`,
  the domain's `eshu_dp_reducer_executions_total` rate, and
  `eshu_runtime_domain_oldest_age_seconds`: a storm has `replay_flagged` near
  the execution rate, `reopened` flat, and age rising. Consumers see it as
  `eshu_dp_security_alert_reconciliation_impact_wait_total{outcome="deferred_in_flight"}`.
- **Operator signal.** `eshu_dp_supply_chain_suppression_decisions_total` with
  `outcome=advisory_retracted`, the `suppression_advisory_retracted=` field
  of the evidence summary, and the `advisory_retracted_findings` sub-signal.
- **Re-key wave.** A late alias merges two groups and a withdrawal or a
  removed alias splits one; each change re-keys the affected findings and carries operator suppressions across it (#10408, contract in `doc.go`, wave mechanics and freshness bound in `HOLDER_FANOUT.md`). Suppressions match through the whole group member set (#10409: each populated scope `cve_id`/`advisory_id` is tested against the finding's matchable set, which is the group member ids plus its own, conjunctive per field, never widened through `upstream`/`related`).

## Files

Non-test files fall into these groups: the `impact*` and other short-named
files (impact builders, ecosystem matchers, reachability, anchoring, writers),
the suppression-story files (`evaluation.go`, `decode.go`, `reasons.go`,
`scope.go`), and the `go_reachability*` files (Go module/call reachability
classifier). Test files sit beside the code they cover. No file repeats the directory name.

| File | Covers |
| --- | --- |
| `impact.go` | `SupplyChainImpactHandler`, finding pipeline; `attachment_wait.go` holds the #11105 sibling wait: before the fencing token and every load, a pass whose own scope generation's `sbom_attestation_attachment` work is in flight defers with the non-counting `supply_chain_impact_sbom_attachment_not_ready` (parked, woken by the attachment Ack, bounded by `crossscope.ProducerReadinessMaxWait`); contract in `doc.go`, signals in `eshu_dp_supply_chain_impact_attachment_wait_total` |
| `fanout.go` | the holder fan-out: port, stamp, one-hop rule, disjoint clear, continuation, retryable failure class; `fanout_split.go` holds the #10643 adaptive split (per-id mass probe, hot-singleton planning, bounded parallel statements, coalescing hot singletons onto a single 17-bucket token-open statement with automatic 16-range timeout fallback, #11974) and `fanout_key_range.go` the key-range read definitions (foreign-member token arm, #10643 PR 2); `scoped_pass.go` holds the #9779 scoped evidence scope; `manifest_trigger.go` and `manifest_change.go` hold the #9874 manifest marker branch; `FindHolderScopes` routes `<= 1024B` lookups onto the 17-bucket token-open query under `force_custom_plan` and falls back to the group `members` (`?|`) arm only above 1024B (#10564, #11974) |
| `writer_changed.go` | the content digest and the changed-row and recovery reads (member ids unioned into the changed and recovery CVE sets), plus the touched advisory-group set (coalesced group ids plus member-derived priors for identity-changed rows, #10408 D2) and the genuine identity-change report (#10408 D6) |
| `suppression_carry.go`, `rekey_signals.go` | the re-key tally and operator signal (#10408 L3/L7): the carry/orphan tally over loaded suppressions and findings, then the closed outcome classifier (`merge`, `split`, `member_only`, `retire_only`) over the writer's genuine identity-change report, the per-pass counter, and the magnitude sub-signals; silent on a no-identity-change pass |
| `finding.go` | `SupplyChainImpactFinding` (carries the `Suppression` field: impact + suppression are one unit) |
| `profile.go` | `DetectionProfile` and `classifySupplyChainImpactDetectionProfile`: classifies exact installed-version findings with allowlisted match reasons — including release-line-verified `apk_affected_range` / `dpkg_affected_range` and Go semver `go_semver_affected_range` / `go_semver_known_fixed` (#13146) — as `precise`, while keeping `apk_known_fixed` / `dpkg_known_fixed` as `comprehensive` because their emitters are reachable without release evidence |
| `writer.go` | `PostgresSupplyChainImpactWriter`, batched versioned inserts |
| `writer_retract.go` | Replace-set transaction (#6831): per-(scope, generation) advisory lock, upsert, tombstone of superseded findings |
| `suppression_fanout_wire.go` | Suppression-only fan-out wiring (#10019): the writer-transaction diff reads, the statement bound, the pass report, and the diff signals |
| `winners_maintainer.go` | `SupplyChainImpactWinnersMaintainer` read-model resweep (writes changed rows only, skips while another is in flight, #9774) and its span, metrics, and log; `winners_keyed_maintainer.go` and `winners_keyed.go` add the keyed resweep (#9805): the leased keyed tick, the dirty-log gauges and the capture contracts. The writer names a changed finding's key in its own transaction (and counts fact_upsert and fact_retract as it appends them); migration 272 triggers name the keys of pointer flips and scanner publishes, and the maintainer counts those sources when it consumes them. A rewrite with an unchanged content digest names nothing. One pass stages one dirty row per key (#11411): the upsert capture leaves out the keys the pass's own retraction tombstones, because the retraction stages them in the same transaction. The keyed tick's budgeted scope expansion (#11836) reports `ScopePairsExpanded`, `ScopePairsDeferred` and `ScopeRowsExpanded` on the span and the commit log line, and `DirtyLogStats.ScopeMarks` feeds the queued scope-marks gauge. |
| `winners_lease.go` | Winners lease claim/release helpers (#12560): every claim (tick and sharded tick) and release runs on a shutdown-surviving context bounded at 10s (up to 20s shutdown delay: 10s claim + 10s release); `ReleasePartitionLease` begins its transaction on the release context, so its `COMMIT` is bounded too; every claim error is followed by an owner-scoped release, and a release failure WARN carries `release_trigger` (`claim_error` with `claim_error`, or `cycle_exit`) |
| `evaluation.go`, `decode.go`, `reasons.go`, `scope.go` | Suppression story: Decision + Evaluate, decode, reasons, scope match |
| `retraction.go` | Advisory retraction (#9695): per-observation code, per-CVE-group rule, reason text |
| `go_reachability*.go` | Go module/call reachability classification |
| `file_reachability_fold.go` | Folds the JS/TS parser `file` facts the active-evidence branches resolve, and the Python evidence they carry, into reachability evidence at the loader so their payloads are not retained; the standalone Python stage is unchanged (#9781, #9860) |
| `cross_scope_test_doubles_test.go` | Family-local test doubles (each side keeps its own copy) |

## Seams other families use

- Builders: `BuildSupplyChainImpactFindings`,
  `BuildSupplyChainImpactRemediation`, `BuildVulnerabilitySuppressions`,
  `EvaluateSupplyChainSuppression`, `ClassifyGoVulnerabilityReachability`.
- Handler/writers: `SupplyChainImpactHandler`, `SupplyChainImpactWriter`,
  `PostgresSupplyChainImpactWriter`, `SupplyChainImpactWinnersMaintainer`,
  `SupplyChainImpactBeginner`/`SupplyChainImpactTx` (the writer's
  transaction seam).

## Write contract

Each pass's finding set is the complete truth for its `(scope, generation)`.
`PostgresSupplyChainImpactWriter` upserts it and tombstones (never deletes)
every other active finding row of that `(scope, generation)` in one
transaction, behind a `pg_advisory_xact_lock` on that pair, so a superseded
finding -- for example a repo-less row replaced once repository anchoring
arrived -- stops being served (#6831). A pass whose evidence load stopped
short for a cause that can change a finding's identity -- the 8-round
expansion cap or the per-intent evidence budget --
(`SupplyChainImpactWrite.PartialEvidence`) upserts only. The per-key caps the
OS-package, scanner-analysis-scope, resolved-digest and peer-identity stages
used to carry are paged to completion, and a bounded suppression tail does not
block retraction, so a scope larger than one page converges (#7154). Evidence
and measurements:
(#6831),
(#7154).

Truncation is recorded by cause (`evidence_truncation.go`): `active_expansion_rounds`
(the 8-round expansion cap) and `evidence_budget` (the per-intent expansion envelope budget, default 100,000, or the retained raw payload budget, default 256 MiB; folded `file` facts charge neither, #9781) set `PartialEvidence`; `suppression_tail`
(only the `vulnerability.suppression` tail of a read was bounded) does not,
because a suppression is not part of a finding's identity and core evidence is
always loaded in full before the tail is counted, so that pass still retracts
and only discards its suppression candidates. The OS-package read is narrowed to
the intent's affected-package lookup keys and drained in one snapshot
(`ListOSPackageAdvisoryFactEnvelopes(ecosystems, packageIDs, limit)`); the
digest and repository-id filters read in chunks of 256. Operators see a stuck scope through
`eshu_dp_supply_chain_impact_evidence_truncated_total{domain,reason}`, one WARN log line naming the scope and generation, and the process-local `eshu_dp_supply_chain_impact_partial_scopes{cause}` and `..._evidence_budget_ratio` gauges (#9778, fed by `recordEvidenceHeadroom` after an admitted write).
A pass that is partial (`active_expansion_rounds`, `evidence_budget`, or `manifest_refused`; never the suppression tail) stamps the marker `active supply-chain evidence expansion limit reached` into `MissingEvidence` on every finding it writes (`active_expansion.go`). It stamps all of them because the pass cannot name the findings the cut kept it from reaching, and it removes nothing. Read the marker as: this copy came from a pass whose evidence load stopped short, so any evidence field, the status, or the row's existence may be incomplete. The marker has no weight of its own. It loses 5 points only through the one flat `missing_evidence_present` contribution that any non-empty `MissingEvidence` earns: up to 5; 0 when the finding already misses other evidence, or when the known-fixed cap (20) or the 0 clamp absorbs it. `priority_truncation_marker_test.go` pins both cases against the shipped function. Winner rank (`priority_score DESC, has_payload_finding_id DESC, fact_id ASC`) gets no truncation term, and narrowing the stamp is not approved (#11150). Open follow-ups: a truncated-ness rank term is deferred until after the #9432 cutover (re-trigger: mixed keys with a truncated tie-winner above 1 percent of keys), and the 8-round cap is #11156. A partial pass disables multi-record alias-graph unioning (a partial alias graph must not form transitive multi-record components) but still applies the operator deny lists (#11111) and re-keys non-denied, non-withdrawn, within-cap records whose own ids and aliases name exactly one canonical CVE onto that CVE (#11103); multi-CVE ambiguous records and zero-CVE advisories keep their per-record keys. Non-OS CVE-keyed findings name `advisory_id` after their canonical CVE and preserve native source advisory ids (GHSA, GO, PYSEC, etc.) in `provenance.advisory_group_members`, while OS-class and OS-vendor findings keep their deciding record advisory id (#9914). The deny lists ship empty.

Each active-evidence call resolves matching fact IDs once from the
index-anchored statements in `storage/postgres/facts/impact`, orders core
then suppression IDs by byte order, keeps the first 2,000 suppressions (more
sets the suppression-tail bool), and fetches payloads in 500-ID primary-key
pages in one snapshot (#8880). The handler prefers the loader's
`ListActiveSupplyChainImpactFactsWithStats` surface and sums its per-statement
rows, seconds, and statement counts into the pass's success-line sub-signals
(`active_evidence_branch_<name>_rows`, `active_evidence_branch_<name>_statements`,
`active_evidence_resolved_fact_ids`, `active_evidence_payload_pages`, `active_evidence_guard_rows`). Evidence:
(#8880). A pass the 8-round cap stopped also reports the unrequested frontier (`rounds_cut_frontier.go`, #11156): the per-arm size of the follow-up filter that was still non-empty (`rounds_cut_frontier_<arm>`, closed set of the 13 filter arms), `rounds_cut_rounds`, and `rounds_cut_envelopes` as sub-signals, plus one INFO line `supply chain impact evidence expansion cut at the round cap`. It observes only: the cap, the partial flag, the stamp, the writes and the counters are unchanged, and a budget cut or a converged pass emits none of it. Read `docs/public/reference/telemetry/supply-chain-active-evidence.md`. Every pass that commits its write also counts `eshu_dp_supply_chain_impact_pass_outcome_total` (`repend_cause.go`, #10972): `repend_cause` (first, retry, drain, fanout_rerun, other_repend, unknown, read from the claim's attempt count, `fanout_remaining`, `fanout_origin` stamp, owed marker and enqueue/cycle timestamps, with no new query), `changed`, and `change_class` (none or unknown; the enrichment-only split is not made because it needs the stored row's fields), plus `pass_reason` (scoped, no_stamp, sentinel, no_seed, out_of_stamp, engaged_protection: the split of the lumped `full` mode), one `supply chain impact pass complete` INFO line and span attributes, and the fan-out's time per site (`eshu_dp_supply_chain_impact_fanout_site_duration_seconds`, sites in_flight_early, inflight_read, holder_reads, holder_prefilter, reopen_loop, state_update, timed by `fanOutSiteTimes` in `fanout_signals.go`); it observes only and changes no write, queue or claim behavior.

Each pass is also fenced (#7142). `Handle` issues a database-issued token from a
Postgres sequence before the evidence load (`SupplyChainImpactFencingTokenIssuer`);
the writer takes the advisory lock, then runs a compare-and-set on
`supply_chain_impact_write_admission` (a pass whose token is older than one
already admitted is rejected whole with the retryable, non-counting
`supply_chain_impact_write_superseded` error), then upserts rows stamped with the
token, then retracts with `fencing_token <= token` and stamps the tombstones with
it. A missing issuer or a zero token fails closed. A scope that stays superseded
means two workers keep overtaking each other or the sequence lags the admitted
watermark after a restore or manual reset; the repair is to stop every reducer replica, run the migration 154 seed by hand and restart them (the seed is not live-safe), as the evidence note describes. Rolling back to a reducer that predates the token freezes the
rows the new reducer stamped; the evidence note has the reset SQL to run first (Evidence: #7142).

The write transaction also times itself per statement group (#11430) — `conflict_lock`, `suppression_diff`, `affected_product_diff`, `admission`, `stored_read`, `fact_insert` (one pass-level aggregate for all bulk-insert chunks), `supports_upsert`, `winners_capture`, `retract`, `supports_delete`, `recovery_read`, `pass_state`, `go_evidence_close`, `commit` — with clock reads and struct stores inside the tx only, recorded after the commit or rollback returns under `eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds{statement,outcome}` (`committed`, or `rolled_back` for every failure including a go-evidence recheck abort); a rolled-back pass keeps the groups that ran, and the statements, order, and round-trips are unchanged.

In `#11943` Stage 2B-1 (behind `AssetIndexBackfillEnabled`, `AssetOwnedEvaluationEnabled`, and `VulnIntelCutoverEnabled` on `SupplyChainImpactHandler`; the handler zero value keeps all three off so unit tests stay isolated, while `cmd/reducer` wiring defaults all three on since #12921 with explicit `=false` as the rollback opt-out), `SupplyChainImpactHandler` can sync normalized catalog/asset key indexes via `SupplyChainImpactCatalogAssetIndexPort`, run full-ecosystem asset-owned evaluation (including delta-overlaid git manifests, SBOM+CPE, OCI, non-derived `scanner_worker` OS scopes excluding `image://derived/`, `package_registry`, and `security_alert`, deferring non-counting with `supply_chain_impact_catalog_asset_index_not_ready` until index markers converge), and fail-closed cutover `vuln-intel://` passes to catalog-index sync plus set-based dirty invalidation (skipping `FindHolderScopes` and stopping `vuln-intel://` finding writes); a cutover pass returns a bounded empty `Replace` `CrossScopeInterest` (`ProducerRelevant=false`, #11920) so its Ack never flips `cross_scope_interest_unbounded` and completion fan-out never reopens it (#13175). In Stage 2B-3, every non-`vuln-intel://` pass under active cutover (`IsCutoverReady`) except SBOM scopes takes the same bypass (`postWriteCutoverBypass` in `fanout_origin.go`): zero holder reads and zero reopens, keeping only its own `UpdateFanOutState` / `ClearReplayFlagIfStampSeen` bookkeeping and the operator-suppression `winners_cve_owner_idx` invalidation. Advisory changes reach assets through catalog dirty triggers and suppression changes through suppression invalidation, while `sbom://` / `sbom_attestation:` / `sbom-attestation:` passes (`isSBOMScopeID`) retain legacy holder fan-out with `vuln-intel://` holders skipped so attached `oci_registry:` scopes still reopen on later component retractions.
- Types: `SupplyChainImpactFinding`, `SupplyChainImpactFactFilter`,
  `SupplyChainImpactWrite`, `SupplyChainImpactWriteResult`,
  `SupplyChainSuppressionDecision`, `SupplyChainSuppressionState`,
  `GoVulnerabilityFinding`, `JVMReachabilityFactFilter`.
- Scope-file delegation (#13009): when `FactLoader` wires all three dedicated reachability file loaders (JS/TS `ListActiveSupplyChainImpactFacts` + `FileReachabilityFold`, Python `FoldPythonReachabilityFiles`, and JVM `ListActiveJVMReachabilityFacts`), `load_scope_facts` omits `file` and emits `scope_files_delegated=1` on `Result.SubSignals`. Stub loaders missing any of the three retain `file` in `load_scope_facts` (`scope_files_delegated=0`).

## Dependency rule

One-way imports only: this package reads the shared tier (`contract`,
`factload`, `factdecode`, `factwrite`, `schemadecode`, `crossscope`,
`payloadcore`, `supplychainmodel`), the sibling `cpe`, `ssm`, and `lifecycle`
subpackages for deterministic NVD CPE matching against Maven manifests and
coherent AWS SSM host inventory, AMI/host SBOM projection without container
digests, and Java/framework EOL risk signals, the already-extracted `cicdrun`,
`containerimage`, `servicecatalog`, `correlation`, `source`, and
`securityalert` subpackages (exported consts, fact kinds, and
alert/consumption types only), plus `facts`, `sbomattest`, `ssmhost`,
`packageidentity`, `telemetry`, `truth`, `environment`, `facts/ssmhost`,
`storage/postgres/facts/payload` (exact-int64 fact payload decoding for
first-seen stamping and the typed file-payload fallback), and the SDK
`factschema`. It never imports the parent reducer package. The parent
references it only through `supplychaincore`-qualified names; external callers
keep their `reducer.X` spelling through the supply_chain_impact stanza in the
parent's `compat_correlation.go`.
