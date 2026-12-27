# Collector Satellite Generic Cursor Rollout Ledger

Status: Wave 0 contract locked (`arbiter-eshu` binding rulings recorded); Release T rollback floors merged and tagged (6/6); Release E rollout in progress
Core Prerequisite: `eshu-hq/eshu#13386` (`e54086529b`, deployed on both the QA environment and the production environment)
Design Reference: [generic-collector-cursors-and-delta-infra.md](./generic-collector-cursors-and-delta-infra.md)

## Goal Scope & Authorization Summary

- **CONSENT:** push, PR creation, PR merge, satellite release tags/images (external SDK releases are NOT authorized), QA environment rollout (read-only DB inspection), production environment rollout (after QA soak + telemetry proof + arbiter-eshu sign-off, read-only DB inspection).
- **TARGETS:** `docs/internal/design/collector-satellite-cursor-rollout-ledger.md`, pushed and merged.
- **Collision Guard:** Do not edit eshu-collector-git, eshu-api, eshu-mcp, `go/internal/storage/localgraph/`, or eshu-agent-kit.

## Wire Contract & SDK Pin (Locked in Wave 0)

- **Host-to-satellite injection:** `Request.Config["host_scope_cursor"]` (omitted on cursor miss; injected automatically by `extensionhost.Source` from `collector_scope_cursors` on hit).
- **Satellite-to-host emission:** Optional top-level `"cursor"` JSON object alongside `collector.Result` decoded by `extensionhost.ProcessRunner` / `OCIRunner` (`decodePagedSDKResult`). Supported for both single-shot `collector-sdk/v1alpha1` and final-page `collector-sdk/v1alpha3` results (pinned by `TestScopeCursorV1Alpha1WireAndLifecycle`).
- **SDK Pins:** Core `go/go.mod` pins `github.com/eshu-hq/eshu-sdk/collector v0.4.1`; external satellites stay on published `v0.3.0` (neither version exports cursor types, so no external SDK release is needed for this rollout).
- **Host-Enforced Wire Bounds (`go/internal/collector/extensionhost/scope_cursor.go`):**
  - `cursor_value` <= 4096 bytes, no NUL (`\x00`)
  - `etag` <= 512 bytes, no CR/LF/NUL
  - `serial` <= 256 bytes, no CR/LF/NUL
  - `watermark_at`: optional RFC3339 timestamp (`time.Parse(time.RFC3339, raw)`)
  - `metadata`: <= 16 entries, key 1..64 bytes (no NUL), value <= 256 bytes (no NUL), compact JSON <= 4096 bytes
  - `hold: true` must carry zero advance fields; `hold: false` requires at least one of `cursor_value`, `etag`, `serial`, or `watermark_at`
  - Never emit `"cursor"` on `retryable`, `terminal`, or intermediate `v1alpha3` (`page.more=true`) pages (host rejects terminal with `invalid_result`).
- **Satellite-Enforced Guard Metadata (Release Gate, not Host Decoder):** Each emitting satellite's release conformance suite enforces three keys inside `cursor.metadata` (`config_fingerprint`, `digest_version`, and `full_at` enforcing `full_reconcile_max_age`: 6h for Class C delete-blind watermarks, 24h ceiling for Classes A/B/D). The host decoder validates only generic metadata bounds and does not require these keys.
- **Satellite-Enforced Partial & Degraded Rule (Release Gate, not Host Decoder):** Because core `IngestionStore` commits both `ResultPartial` and degraded `ResultComplete` as full-snapshot replacement generations (`TriggerKindSnapshot`, `IsDelta = false`), emitting `{"hold": true}` on a committed degraded/partial snapshot would leave `collector_scope_cursors` pinned to the prior clean digest/etag/watermark — causing a subsequent recovered clean claim to falsely short-circuit to `ResultUnchanged` and strand the graph on the degraded generation until the backstop expires. Per-satellite release conformance tests therefore require every committed `ResultPartial` or degraded `ResultComplete` (truncation, cap hit, warning, skipped items, or AWS carry-forward fallback) to emit an explicit unconfirmed sentinel advance (`{"cursor_value": "<collector>-unconfirmed", "hold": false}` with `etag`, `serial`, `watermark_at`, and `metadata` omitted/empty), and prove via regression test that `clean(A) -> degraded/partial(B) -> clean(A)` commits A in full and never returns `ResultUnchanged`. Reserve `{"hold": true}` strictly for non-superseding outcomes where no generation replaces the clean active snapshot (such as `ResultUnchanged` or future additive delta collectors); `ResultRetryable` and `ResultTerminal` must omit `"cursor"` entirely.
- **Operator Diagnostics (Two Distinct Namespaces):**
  - **Satellite stderr JSON line (local diagnostic namespace):** `{"event":"scope_cursor","cursor_decision":"..."}` using closed satellite labels (`miss`, `unchanged`, `advanced`, `held`, `ignored_invalid`, `backstop_forced`).
  - **Host OTEL metric (core namespace):** `eshu_dp_collector_cursor_decisions_total{collector_kind, outcome}` using closed host labels (`injected`, `miss`, `advanced`, `unchanged_short_circuit`, `held`, `cas_conflict`, `invalid_cursor`, `other`).
- **Core Compatibility Floor (`arbiter-eshu` P1-1 Ruling):** Release T (tolerance-only) manifests stay at `compatibleCore: ">=0.0.5 <0.2.0"`. All 12 emitting Release E manifests bump `compatibleCore` to `">=0.1.1 <0.2.0"` so pre-`#13386` tagged cores (`v0.1.0`, whose `decodePagedSDKResult` rejects unknown top-level `"cursor"`) fail closed at activation with `ErrorCodeIncompatibleCore`, while `"dev"` cores and future `v0.1.1+` releases are admitted (pinned by `TestVerifyCompatibleCoreSatelliteCursorFloors`). Residual risk: `"dev"` skips semver range comparison, so operators asserting `ESHU_COMPONENT_CORE_VERSION=dev` must ensure core includes `#13386` via deploy pin.

## Canonical Shared Helper (Satellite Package scopecursor)

Authoritative published reference lives in the merged Release T satellite tags (for example `eshu-collector-kubernetes-live@v0.2.2` and `eshu-collector-grafana@v0.1.8`). Each adopting satellite release copies the helper byte-identically and verifies digests with `shasum -a 256` against the table below (tracked in the matrix column):

| Satellite Helper File | Canonical SHA-256 |
| --- | --- |
| doc file (package documentation) | `a9b729b652d713a64c998868077baebf17456f5539ec467efe910a697fafec62` |
| implementation file (unified RFC3339 codec, bounds, guards, logger) | `23547eb599849f662ff6d68b1500841d7b468da563d0b0bdc2a2fc053604474f` |
| unit test file (bounds table, literal-bounds pin, fail-open suite) | `8400ebbd77512b4ef9302611c257cd414ee98c01ba0e84675834330611860c4d` |
| Combined (`cat doc.go scopecursor.go \| shasum -a 256`) | `367775dafa9fdb03130d4b2ef945091531b208813b6fee3a2060bd7917a46dd3` |

## Binding `arbiter-eshu` Rulings (Recorded)

1. **SDK pin & helper:** Keep external satellites on `eshu-sdk/collector v0.3.0`; ship byte-identical scopecursor helper in each satellite; replace `command.Run` in sbom-attestation and vault-live with parity-proven staged stdio encoding verified by a differential golden test.
2. **Protocol version:** Keep existing `sdkProtocol` (`v1alpha1` on 12 satellites, `v1alpha3` on aws-cloud). Land this test-and-doc-only core PR pinning `v1alpha1` + `"cursor"` before merging any emitting Release E PR.
3. **Two-step tolerance-then-emission for strict-config satellites:** Satellites whose deployed image decodes `Request.Config` with `DisallowUnknownFields()` ship **Release T (tolerant)** to the QA environment and the production environment BEFORE **Release E (emitting)** is deployed, establishing Release T as the safe rollback floor without ever deleting production `collector_scope_cursors` rows. Non-strict satellites already tolerate `host_scope_cursor` on their currently deployed images and still add tolerance fixture tests.
4. **Probe classes & Wave 2 full-snapshot invariant:** `IngestionStore` commits non-Git `complete` generations as full snapshots (`IsDelta = false`); emitting partial-slice `ResultComplete` would silently retire untouched resources. Wave 2 aws-cloud and gcp-cloud adopt Class D content-digest cursors (with AWS carry-forward / zero-warning guard) and defer delta-hint injection + non-Git delta generations to dedicated core issues. kubernetes-live adopts Class D in Step 1 (Step 2 bounded watch probe gated on kind-cluster proof).
5. **PagerDuty DEFER:** eshu-collector-pagerduty is explicitly **DEFERRED** because PagerDuty `/incidents?since=` filters on creation time, making Class C watermarks blind to status transitions on older incidents.
6. **Release E `compatibleCore` floor (`P1-1`):** All 12 emitting Release E manifests declare `compatibleCore: ">=0.1.1 <0.2.0"` (keeping Release T at `">=0.0.5 <0.2.0"`), verified through `component.Policy.Verify` in `TestVerifyCompatibleCoreSatelliteCursorFloors`.
7. **Unconfirmed sentinel on committed partial/degraded snapshots:** Because `extensionhost` routes both `ResultPartial` and degraded `ResultComplete` through full-snapshot `commitScopeGeneration` while `{"hold": true}` leaves `collector_scope_cursors` pinned to the prior clean token, all 12 full-snapshot Release E satellites emit `{"cursor_value": "<collector>-unconfirmed", "hold": false}` (clearing `etag`, `serial`, `watermark_at`, and `metadata`) on any committed partial/degraded scan instead of `{"hold": true}`. Each satellite's release gate proves `clean(A) -> degraded/partial(B) -> clean(A)` commits A and never returns `ResultUnchanged`, and proves a stored sentinel never matches a subsequent claim as `ResultUnchanged`.

## Satellite Rollout Matrix (All 13 Non-Git Collector Satellites)

| Lane | Repository | Collector Kind | SDK Pin | Protocol | Strict Config? | Probe Class | Conditional / Cursor Mechanism | Fallback on Invalidation / Backstop | Release T (Rollback Floor) | Release E Tag / Digest | Helper SHA-256 Match | Status |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1A-tfstate | eshu-collector-terraform-state | `terraform_state` | `v0.3.0` | `v1alpha1` | No | A + serial | S3/GCS/AzureRM/HCP `If-None-Match` HTTP 304 + `(lineage, serial)` + ETag match | Lineage change, 412/410, invalid cursor, or 24h backstop -> full download/parse; partial/degraded -> `terraform-state-unconfirmed` sentinel | Pre-existing (non-strict) | PR #50 open (`v0.3.0`) | `23547eb5` | PR open |
| 1B-secalert | eshu-collector-security-alerts | `security_alert` | `v0.3.0` | `v1alpha1` | **Yes** | A (per-page 304) / D | Per-page GitHub `If-None-Match` (304 on all pages) + full-scope digest fallback | Any 200 page, 410/412, invalid cursor, or 24h backstop -> full shard scan; partial/truncated -> `security-alerts-unconfirmed` sentinel | `v0.2.1` (`sha256:2bfbd8ab...`) | In progress (`v0.3.0`) | `23547eb5` | Release T tagged |
| 1C-oci | eshu-collector-oci-registry | `oci_registry` | `v0.3.0` | `v1alpha1` | **Yes** | B | `(repo, tag, manifest digest)` + referrers index digest hash (`cursor_value`) | Digest mismatch, invalid cursor, or 24h backstop -> full scan; partial/warning -> `oci-registry-unconfirmed` sentinel | `v0.3.1` (`sha256:995b3833...`) | In progress (`v0.4.0`) | `23547eb5` | Release T tagged |
| 1C-pkg | eshu-collector-package-registry | `package_registry` | `v0.3.0` | `v1alpha1` | **Yes** | B / A | Conditional `If-None-Match` HTTP 304 + version-index digest (`cursor_value`, `etag`) | 200/mismatch, 410/412, invalid cursor, or 24h backstop -> full metadata parse; partial -> `package-registry-unconfirmed` sentinel | `v0.2.1` (`sha256:69aca0f8...`) | In progress (`v0.3.0`) | `23547eb5` | Release T tagged |
| 1C-sbom | eshu-collector-sbom-attestation | `sbom_attestation` | `v0.3.0` | `v1alpha1` | No (`command.Run` replaced) | B | Target digest + OCI referrers/attestation index digest (`cursor_value`, `etag`) | Referrer index change, invalid cursor, or 24h backstop -> full download + verify; partial -> `sbom-attestation-unconfirmed` sentinel | Pre-existing (non-strict) | In progress (`v0.3.0`) | Pending | In progress |
| 1D-confluence | eshu-collector-confluence | `documentation` | `v0.3.0` | `v1alpha1` | No | C | Space `lastModified` watermark probe (5m overlap) + content digest | Any page updated, invalid cursor, or 6h backstop -> full space scan; partial -> `confluence-unconfirmed` sentinel | Pre-existing (non-strict) | PR #37 open (`v0.3.0`) | `23547eb5` | PR open |
| 1D-grafana | eshu-collector-grafana | `grafana` | `v0.3.0` | `v1alpha1` | **Yes** | D (or B if versioned) | Canonical metadata/content digest (`cursor_value`) | Digest mismatch, invalid cursor, or 24h backstop -> full emit; partial/truncated -> `grafana-unconfirmed` sentinel | `v0.1.8` (`sha256:db26c14c...`) | In progress (`v0.2.0`) | `23547eb5` | Release T tagged |
| 1D-vault | eshu-collector-vault-live | `vault_live` | `v0.3.0` | `v1alpha1` | No (`command.Run` replaced) | D | Canonical share-safe fact digest (`cursor_value`, zero secret material) | Digest mismatch, invalid cursor, or 24h backstop -> full emit; partial/degraded -> `vault-live-unconfirmed` sentinel | Pre-existing (non-strict) | PR #43 open (`v0.3.0`) | `23547eb5` | PR open |
| 1D-jira | eshu-collector-jira | `jira` | `v0.3.0` | `v1alpha1` | **Yes** | C | JQL `updated >=` minute-rounded watermark probe (5m overlap) + `maxResults=1` | >=1 issue updated, invalid cursor, or 6h backstop -> full project scan; partial -> `jira-unconfirmed` sentinel | `v0.2.1` (`sha256:f7ae7747...`) | In progress (`v0.3.0`) | `23547eb5` | Release T tagged |
| 1D-pagerduty | eshu-collector-pagerduty | `pagerduty` | `v0.3.0` | `v1alpha1` | **Yes** | **DEFER** | Arbiter-DEFERred: `/incidents?since=` keys on creation time, blind to status updates on older incidents | Unchanged; no cursor stored or injected | N/A | DEFER | N/A | Arbiter-DEFERred |
| 2A-k8s | eshu-collector-kubernetes-live | `kubernetes_live` | `v0.3.0` | `v1alpha1` | **Yes** | D (Step 1) | Step 1: Canonical snapshot digest + 24h age cap (Step 2 watch probe gated on kind-cluster proof) | Digest mismatch, invalid cursor, or age cap -> full relist; partial/degraded -> `kubernetes-live-unconfirmed` sentinel | `v0.2.2` (`sha256:2d4f249e...`) | In progress (`v0.3.0`) | `23547eb5` | Release T tagged |
| 2B-aws | eshu-collector-aws-cloud | `aws` | `v0.3.0` | `v1alpha3` | No | D | Full-stream fact digest (`cursor_value`) on final page; unchanged only with 0 warnings/failures/carry-forward | Any service failure, warning, carry-forward, invalid cursor, or 24h backstop -> full emit + `aws-cloud-unconfirmed` sentinel | Pre-existing (non-strict) | PR #144 open (`v0.3.0`) | `23547eb5` | PR open |
| 2C-gcp | eshu-collector-gcp-cloud | `gcp` | `v0.3.0` | `v1alpha1` | No | D | `ContentDigest(envelopes)` (`cursor_value`); unchanged only with 0 warnings/partial | Any warning/partial, invalid cursor, or 24h backstop -> full emit + `gcp-cloud-unconfirmed` sentinel | Pre-existing (non-strict) | PR #50 open (`v0.3.0`) | `23547eb5` | PR open |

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
