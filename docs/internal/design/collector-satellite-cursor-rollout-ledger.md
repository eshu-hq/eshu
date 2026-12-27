# Collector Satellite Generic Cursor Rollout Ledger

Status: Wave 0 contract locked (arbiter-eshu binding ruling recorded); Wave 1–3 execution in progress
Core Prerequisite: `eshu-hq/eshu#13386` (`e54086529b`, deployed on both the QA environment and the production environment)
Design Reference: [generic-collector-cursors-and-delta-infra.md](./generic-collector-cursors-and-delta-infra.md)

## Goal Scope & Authorization Summary

- **CONSENT:** push, PR creation, PR merge, satellite release tags/images (external SDK releases are NOT authorized), QA environment rollout (read-only DB inspection), production environment rollout (after QA soak + telemetry proof + arbiter-eshu sign-off, read-only DB inspection).
- **TARGETS:** `docs/internal/design/collector-satellite-cursor-rollout-ledger.md`, pushed and merged.
- **Collision Guard:** Do not edit eshu-collector-git, eshu-api, eshu-mcp, `go/internal/storage/localgraph/`, or eshu-agent-kit.

## Wire Contract & SDK Pin (Locked in Wave 0)

- **Host-to-satellite injection:** `Request.Config["host_scope_cursor"]` (omitted on cursor miss; injected automatically by `extensionhost.Source` from `collector_scope_cursors` on hit).
- **Satellite-to-host emission:** Optional top-level `"cursor"` JSON object alongside `collector.Result` decoded by `extensionhost.ProcessRunner` / `OCIRunner` (`decodePagedSDKResult`). Supported for both single-shot `collector-sdk/v1alpha1` and final-page `collector-sdk/v1alpha3` results (pinned by `TestScopeCursorV1Alpha1WireAndLifecycle`).
- **SDK Pin:** All 13 satellites stay on published `github.com/eshu-hq/eshu-sdk/collector v0.3.0` (no external SDK release/tag required; `v0.4.1` is unrelated to cursors).
- **Wire Bounds (enforced identically in `go/internal/collector/extensionhost/scope_cursor.go` and each satellite's scopecursor helper):**
  - `cursor_value` <= 4096 bytes, no NUL (`\x00`)
  - `etag` <= 512 bytes, no CR/LF/NUL
  - `serial` <= 256 bytes, no CR/LF/NUL
  - `watermark_at`: optional RFC3339 timestamp
  - `metadata`: <= 16 entries, key 1..64 bytes (no NUL), value <= 256 bytes (no NUL), compact JSON <= 4096 bytes
  - `hold: true` must carry zero advance fields; `hold: false` requires at least one of `cursor_value`, `etag`, `serial`, or `watermark_at`
  - Never emit `"cursor"` on `retryable`, `terminal`, or intermediate `v1alpha3` (`page.more=true`) pages.
- **Mandatory Guard Metadata (`cursor.metadata`):**
  - `config_fingerprint`: hash of effective non-secret config (scope, filters, allowlists)
  - `digest_version`: static version string of fact-shaping/schema mapping
  - `full_at`: RFC3339 timestamp of last authoritative full emit (enforces `full_reconcile_max_age`: 6h for Class C delete-blind watermarks, 24h ceiling for Classes A/B/D)
- **Partial & Degraded Rule:** Every `ResultPartial` and any degraded `ResultComplete` (truncation, cap hit, warning, or AWS carry-forward fallback) MUST emit `"cursor": {"hold": true}` explicitly (never omit cursor on partial).
- **Operator Diagnostics:** Every adopting satellite emits one bounded structured JSON line to stderr per claim with closed `cursor_decision` (`miss`, `unchanged`, `advanced`, `held`, `ignored_invalid`, `backstop_forced`) alongside host metric `eshu_dp_collector_cursor_decisions_total{collector_kind, outcome}`.

## Canonical Shared Helper (Satellite Package scopecursor)

Canonical target copy for the scopecursor internal package in every adopting satellite repository. Each adopting satellite release must copy these files byte-identically and verify their SHA-256 digests at release time (tracked in the matrix column below):

| Satellite Helper File | Canonical SHA-256 |
| --- | --- |
| doc file (package documentation) | `a9b729b652d713a64c998868077baebf17456f5539ec467efe910a697fafec62` |
| implementation file (codec, bounds, guards, logger) | `80a89db821daf7d3d92942ca6633ab50e2e4daf051224cf295ce2c4afba73900` |
| unit test file (bounds table and fail-open suite) | `0926a84ee122c4a00f736e13935556e660ff8ea2afb63d2de2f241b072217c19` |
| Combined (doc + implementation) | `67d59fe2265fb682a5e0325192ee43c3cc26d042b1410eaec71f567178144fd0` |

## Binding `arbiter-eshu` Wave 0 Rulings (Recorded)

1. **SDK pin & helper:** Stay on `eshu-sdk/collector v0.3.0`; ship byte-identical scopecursor helper in each satellite; replace `command.Run` in sbom-attestation and vault-live with parity-proven staged stdio encoding verified by a differential golden test.
2. **Protocol version:** Keep existing `sdkProtocol` (`v1alpha1` on 12 satellites, `v1alpha3` on aws-cloud). Land this test-and-doc-only core PR pinning `v1alpha1` + `"cursor"` before any emitting release.
3. **Two-step tolerance-then-emission for strict-config satellites:** Satellites whose deployed image decodes `Request.Config` with `DisallowUnknownFields()` MUST ship **Release T (tolerant)** to the QA environment and the production environment BEFORE **Release E (emitting)** is deployed, establishing Release T as the safe rollback floor without ever deleting production `collector_scope_cursors` rows. Non-strict satellites already tolerate `host_scope_cursor` on their currently deployed images and still add tolerance fixture tests.
4. **Probe classes & Wave 2 full-snapshot invariant:** `IngestionStore` commits non-Git `complete` generations as full snapshots (`IsDelta = false`); emitting partial-slice `ResultComplete` would silently retire untouched resources. Wave 2 aws-cloud and gcp-cloud adopt Class D content-digest cursors (with AWS carry-forward / zero-warning guard) and defer delta-hint injection + non-Git delta generations to dedicated core issues. kubernetes-live adopts Class D in Step 1 (with optional Step 2 bounded watch probe strictly as an unchanged detector with full-relist fallback on any event/410/403/stream cut).
5. **PagerDuty DEFER:** eshu-collector-pagerduty is explicitly **DEFERRED** because PagerDuty `/incidents?since=` filters on creation time, making Class C watermarks blind to status transitions on older incidents.

## Satellite Rollout Matrix (All 13 Non-Git Collector Satellites)

| Wave | Repository | Collector Kind | SDK Pin | Protocol | Strict Config? | Probe Class | Conditional / Cursor Mechanism | Fallback on Invalidation / Backstop | Release T (Rollback Floor) | Release E Tag / Digest | Helper SHA-256 Match | Status |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1A | eshu-collector-terraform-state | `terraform_state` | `v0.3.0` | `v1alpha1` | No | A + serial | S3/GCS/AzureRM/HCP `If-None-Match` HTTP 304 + `(lineage, serial)` + ETag match | Lineage change, 412/410, invalid cursor, or 24h backstop -> full download/parse; partial -> `hold: true` | Pre-existing (non-strict) | Pending | Pending | Planned |
| 1B | eshu-collector-security-alerts | `security_alert` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | A (per-page 304) / D | Per-page GitHub `If-None-Match` (304 on all pages) + full-scope digest fallback | Any 200 page, 410/412, invalid cursor, or 24h backstop -> full shard scan; partial/truncated -> `hold: true` | Pending | Pending | Pending | Planned |
| 1C | eshu-collector-oci-registry | `oci_registry` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | B | `(repo, tag, manifest digest)` + referrers index digest hash (`cursor_value`) | Digest mismatch, invalid cursor, or 24h backstop -> full scan; partial/warning -> `hold: true` | Pending | Pending | Pending | Planned |
| 1C | eshu-collector-package-registry | `package_registry` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | B / A | Conditional `If-None-Match` HTTP 304 + version-index digest (`cursor_value`, `etag`) | 200/mismatch, 410/412, invalid cursor, or 24h backstop -> full metadata parse; partial -> `hold: true` | Pending | Pending | Pending | Planned |
| 1C | eshu-collector-sbom-attestation | `sbom_attestation` | `v0.3.0` | `v1alpha1` | No (`command.Run` replaced) | B | Target digest + OCI referrers/attestation index digest (`cursor_value`, `etag`) | Referrer index change, invalid cursor, or 24h backstop -> full download + verify; partial -> `hold: true` | Pre-existing (non-strict) | Pending | Pending | Planned |
| 1D | eshu-collector-confluence | `documentation` | `v0.3.0` | `v1alpha1` | No | C | Space `lastModified` watermark probe (5m overlap) + content digest | Any page updated, invalid cursor, or 6h backstop -> full space scan; partial -> `hold: true` | Pre-existing (non-strict) | Pending | Pending | Planned |
| 1D | eshu-collector-grafana | `grafana` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | D (or B if versioned) | Canonical metadata/content digest (`cursor_value`) | Digest mismatch, invalid cursor, or 24h backstop -> full emit; partial/truncated -> `hold: true` | Pending | Pending | Pending | Planned |
| 1D | eshu-collector-vault-live | `vault_live` | `v0.3.0` | `v1alpha1` | No (`command.Run` replaced) | D | Canonical share-safe fact digest (`cursor_value`, zero secret material) | Digest mismatch, invalid cursor, or 24h backstop -> full emit; partial -> `hold: true` | Pre-existing (non-strict) | Pending | Pending | Planned |
| 1D | eshu-collector-jira | `jira` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | C | JQL `updated >=` minute-rounded watermark probe (5m overlap) + `maxResults=1` | >=1 issue updated, invalid cursor, or 6h backstop -> full project scan; partial -> `hold: true` | Pending | Pending | Pending | Planned |
| 1D | eshu-collector-pagerduty | `pagerduty` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | **DEFER** | Arbiter-DEFERred: `/incidents?since=` keys on creation time, blind to status updates on older incidents | Unchanged; no cursor stored or injected | N/A | DEFER | N/A | Arbiter-DEFERred |
| 2A | eshu-collector-kubernetes-live | `kubernetes_live` | `v0.3.0` | `v1alpha1` | **Yes** (strict config decode) | D (Step 1) | Step 1: Canonical snapshot digest + 24h age cap (Step 2 watch probe gated on kind-cluster proof) | Digest mismatch, invalid cursor, or age cap -> full relist; partial -> `hold: true` | Pending | Pending | Pending | Planned |
| 2B | eshu-collector-aws-cloud | `aws` | `v0.3.0` | `v1alpha3` | No | D | Typed-evidence digest (`cursor_value`) on final page; unchanged only with 0 warnings/failures/carry-forward | Any service failure, warning, carry-forward, invalid cursor, or 24h backstop -> full emit + `hold: true` on partial | Pre-existing (non-strict) | Pending | Pending | Planned |
| 2C | eshu-collector-gcp-cloud | `gcp` | `v0.3.0` | `v1alpha1` | No | D | `ContentDigest(envelopes)` (`cursor_value`); unchanged only with 0 warnings/partial | Any warning/partial, invalid cursor, or 24h backstop -> full emit + `hold: true` on partial | Pre-existing (non-strict) | Pending | Pending | Planned |

## Explicit Arbiter-Approved DEFER Rows

| Item | Reason | Follow-Up Tracking |
| --- | --- | --- |
| eshu-collector-pagerduty conditional watermark cursor | PagerDuty `/incidents?since=` filters on incident creation time rather than update time; a Class C watermark misses status transitions on older incidents without a live-API cassette proving otherwise. | Dedicated follow-up issue for PagerDuty Class D content-digest or log-entry cursor design |
| Core coordinator injection of AWS/GCP `ResourceDeltaBatch` into `Request.Config` | Core `#13386` shipped `CoalesceResourceDeltas` in `go/internal/coordinator/aws/freshness/` and `go/internal/coordinator/gcp/freshness/`, but neither the coordinator nor `extensionhost` wires delta hints onto claims yet; inventing a satellite-side config seam without a producer violates `contract-rigor`. | Dedicated core Eshu issue + arbiter review |
| Non-Git delta-generation support in `IngestionStore` | `IngestionStore` currently treats non-Git `ResultComplete` generations as full scope snapshots (`IsDelta = false`); partial-slice `ResultComplete` would silently retire untouched resources. | Dedicated core Eshu issue + arbiter review |
| Upstream scopecursor helper + `"cursor"` JSON schema into `eshu-sdk/collector` | External SDK releases require manual workflow dispatch + environment approval outside this rollout's authorization; per-satellite byte-identical helpers unblock rollout immediately with SHA-256 drift verification. | Dedicated SDK repository issue + release |

## Live Telemetry Proof (Wave 3 — QA & Production Environments)

### QA Environment Measurements (Pending Wave 3)

| Collector Kind | Before Rollout (Unchanged / Total) | After Rollout (Unchanged / Total) | `eshu_dp_collector_cursor_decisions_total` Breakdown | Dead-Letters / CAS Storms |
| --- | --- | --- | --- | --- |
| Pending Wave 3 soak | — | — | — | — |

### Production Environment Promotion Verification (Pending Wave 3)

- `arbiter-eshu` Promotion Sign-Off: Pending
- `/readyz` & `/admin/status`: Pending
- Read-only `eshu_dp_collector_cursor_decisions_total` verification: Pending
