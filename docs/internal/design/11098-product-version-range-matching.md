# Product Version-Range Matching In Supply-Chain Impact (`#11098`)

- **Status:** Accepted (arbiter ruling recorded on `#11098`)
- **Epic:** `#10860` (bounded active-evidence load and impact correlation accuracy)
- **Follow-up:** `#11743` (PR 2: NVD-to-SBOM arrival-order convergence, gated on Prove-The-Theory-First)
- **Related:** `#11087` (criteria expansion bound), `#11097` (package expansion bound)

## Problem

`componentMatchesAffectedProduct` previously compared NVD `vulnerability.affected_product.criteria` and `sbom.component.cpe` by exact case-insensitive string equality (`strings.EqualFold`). On staging NVD data (`60` active scopes, `33,122` vulnerable rows), `100%` of criteria are CPE 2.3 strings, and `51.5%` (`17,057`) carry a wildcard version (`*`/`-`), of which `41.8%` (`13,853`) carry explicit NVD `version_start_*`/`version_end_*` bounds and `9.7%` (`3,204`) are unbounded wildcards.

Across seven real pinned SBOM component versions (`openssl@3.0.11`, `curl@8.4.0`, `python@3.11.4`, `postgresql@15.3`, `httpd@2.4.57`, `nodejs@20.5.0`, `chrome@130.0.6723.58`), exact-text CPE matching produced `0` matches versus `2,069` real in-range CVEs (`146` out-of-range wildcard CVEs filtered; `0` exact matches lost).

## Decision (Refined Shape B, Two-PR Sequence)

### PR 1 (`#11098`, this change)

1. **Additive minor contract bump (`sdk/go/factschema` + `eshu-sdk/factschema`):**
   - Add four optional `*string` pointer fields (`version_start_including`, `version_start_excluding`, `version_end_including`, `version_end_excluding`) to `vulnerability/v1.AffectedProduct`, regenerate canonical and fixturepack JSON Schemas, and decode them through the typed contracts seam (`supplyChainAffectedProductFromEnvelope`).
   - Keep `VulnerabilityIntelligenceSchemaVersionV1 = "1.0.0"` unchanged so live NVD payloads already emitted under `"1.0.0"` continue to admit cleanly.
2. **Fail-closed CPE 2.3 structural parser and version comparator (`go/internal/reducer/supplychain/core/purl_match.go`):**
   - Preserve exact-text fast path when `!hasBounds && EqualFold(criteria, cpe)` (except when a wildcard-CPE component carries conflicting `PayloadVersion` vs `PURLVersion`, which always fails closed).
   - Parse CPE 2.3 with backslash-escape handling (`\:`), padding missing trailing fields (`len >= 6`) with `*`, matching `(part, vendor, product)` case-insensitively and failing closed if any of the three is empty, `*`, or `-`.
   - Enforce tail-attribute compatibility (`parts[6..12]`): product `*` matches any; product `-` matches `-` or `*` and fails closed on concrete component values; concrete product attributes require case-insensitive equality on the component.
   - Resolve effective component version as `FirstNonBlank(versionFromCPE23Criteria(component.CPE), component.Version)` (preferring upstream CPE version over distro-suffixed `payload.version`); when `component.CPE` has wildcard version and both `PayloadVersion` and `PURLVersion` are present and disagree, fail closed.
   - Implement deterministic fail-closed `compareCPEVersion` supporting arbitrary dot/underscore numeric segments (`15.3 == 15.3.0 < 15.3.1`), attached letter/patch suffixes (`1.1.1 < 1.1.1a < 1.1.1w`, `9.6 < 9.6p1`), pre-release tokens (`6.1.0-rc1 < 6.1.0-rc2 < 6.1.0`), post-release patch tokens (`-pN`, `-rN`, `-spN`, `-patchN`), and ignored `+build` metadata.
   - Fail closed on non-exact unbounded wildcards (`cpeVer` in `{"*", "-"}` with no bounds) for any versioned component because facts do not carry NVD configuration node IDs (`#9696`).
3. **Owned wildcard probe emission & pre-Round-2 CVE/Advisory range gate (`active_filter.go`, `criteria_bound.go`, `evidence_until_stable.go`):**
   - Owned `sbom.component` rows carrying a concrete version emit their exact CPE plus version-wildcarded CPE 2.3 probe strings (`*`-tail and, when concrete tail attributes exist, concrete-tail probes bounded to at most 4 total strings per component for `<= 2` concrete tail attrs, capped at 3 when `> 2`) onto `ProductCriteria` (reusing existing arms and the 8-round cap). Because the SQL probe cap stays `<= 4` per component without exploding `ANY(...)` over `-` (`NA`) tail combinations or all single-attribute subsets when `>= 2` concrete tails are present, any NVD row relying solely on `-` tail slots or dropped 1-attribute subsets is evaluated in-memory when loaded by another probe/CVE and deferred for broader SQL discovery evaluation under `#11743`.
   - Wildcard `vulnerability.affected_product` rows loaded via probes are indexed by `(part, vendor, product)` identity (`O(W + C)`) and only widen `next.CVEIDs` / `next.AdvisoryIDs` when already seeded/own-scope OR when `!product.Negated() && product.Vulnerable && componentMatchesAffectedProduct(ownedComponent, product)` (strictly enforcing scope ownership under `CriteriaExpansionBound`). This blocks mega-wildcard fan-out (e.g. `linux_kernel`'s `24,494` rows / `5,283` CVEs) before Round 2 without adding SQL `LIMIT`s or discarding retained `affected_product` envelopes needed by late-arriving SBOM components.
4. **Multi-component product path resolution (`product.go`, `impact_classify.go`):**
   - Replace `firstSBOMProductImpactPath` with `matchingSBOMProductImpactPaths`, sorting matching paths deterministically and merging `EvidenceFactIDs` across duplicate `(subject_digest, repository_id, observed_version)` entries so output is independent of input envelope order and multiple matching SBOM components or images each emit their own finding.
5. **Operator sub-signals:**
   - Emit `product_range_wildcard_probes`, `product_range_filtered_cves`, and `product_range_unbounded_wildcards_skipped` on every pass (zeros included).

### PR 2 (`#11743`, tracked follow-up)

- PR 1 keeps `BranchSBOMComponentCPE` exact on `fact_records_sbom_component_cpe_idx` with zero `fact_records` DDL.
- `#11743` closes the reverse NVD-to-SBOM arrival order (a newly ingested NVD wildcard CVE arriving after an SBOM scope already converged) after benchmarking Candidate 2b (lightweight SBOM-holder reopen) vs Candidate 2a (partial expression index) under Prove-The-Theory-First.
