# Changelog

All notable changes to `github.com/eshu-hq/eshu/sdk/go/factschema` are
documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Per-fact-kind payload schemas follow the breaking-change policy in
[Contract System v1 §5](../../../docs/internal/design/contract-system-v1.md#5-versioning-and-compatibility-policy):
removing or renaming a field, narrowing a field's type, or changing a stable
key's derivation is a major bump with a decode shim in the same change; an
additive optional field is a minor bump; docs-only is a patch. The **module**
version tracks the highest bump any fact kind needed in that release. See
[SDK Compatibility](../../../docs/public/extend/index.md#sdk-compatibility-and-versioning) for how
this module version lines up with core Eshu releases and fixture-pack pins.

Tags for this module use the Go subdirectory-module format:
`sdk/go/factschema/vX.Y.Z`. The fixture pack
(`sdk/go/factschema/fixturepack`) ships inside this module and has no separate
version — pinning this module pins the fixture pack too.

## [Unreleased]

### Added

- `securityalert/v1` mirrors eshu-sdk `factschema/v0.1.0-rc.29` (Refs
  eshu-hq/eshu#13065): adds `security_alert.scanning_coverage`
  (`ScanningCoverage`, `FactKindSecurityAlertScanningCoverage`,
  `DecodeSecurityAlertScanningCoverage`, `EncodeSecurityAlertScanningCoverage`)
  at schema `1.0.0`, carrying flat, metadata-only per-`(alert_kind, provider)`
  collection completeness verdicts with closed enums for `alert_kind` and
  `collection_coverage_state`, closed-world decode on major 1, canonical and
  `fixturepack` schemas, and valid/invalid fixtures.
- `securityalert/v1` mirrors eshu-sdk `factschema/v0.1.0-rc.28` (Fixes
  eshu-hq/eshu#12785, eshu-hq/eshu-sdk#136): adds the six optional
  `RepositoryAlert` collection-coverage fields (`source_freshness`,
  `collection_coverage_state`, `collection_truncated`,
  `collection_pages_fetched`, `collection_state_filter`,
  `collection_incomplete_reasons`) verbatim to `CodeScanningAlert` and
  `SecretScanningAlert`, keeping closed-world decode rejection on
  `SecretScanningAlert`.
- `aws/v1` mirrors eshu-sdk `factschema/v0.1.0-rc.27` (Part of
  eshu-hq/eshu#12858): adds `aws_cloudtrail_activity_summary`
  (`CloudTrailActivitySummary`, `CloudTrailActivityEvent`,
  `FactKindAWSCloudTrailActivitySummary`,
  `DecodeAWSCloudTrailActivitySummary`, `EncodeAWSCloudTrailActivitySummary`)
  at schema `1.0.0`, plus `securityfinding/v1` additive optional actor session
  fields (`principal_id`, `role_session_name`, `user_name`) and `is_sample`
  mirrored from `v0.1.0-rc.26`.
- `secretsiam/v1` mirrors eshu-sdk `factschema/v0.1.0-rc.25`
  (eshu-hq/eshu-sdk#111, core eshu-hq/eshu#12262): adds
  `vault_identity_group` (`VaultIdentityGroup`, `FactKindVaultIdentityGroup`,
  `DecodeVaultIdentityGroup`, `EncodeVaultIdentityGroup`) at schema `1.0.0`.
  `group_join_key` is required; group ID, name, type, namespace, cluster,
  policy names and join keys, member entity and group IDs, and external alias
  fields are optional.
- Optional plaintext structural fields mirrored from eshu-hq/eshu-sdk#111,
  next to the existing fingerprints: `gcp_dns_record` (`record_name`,
  `targets`); `gcp_iam_policy_observation` (`member_principals`);
  `gcp_image_reference` (`source_kind`, `workload_name`); every Vault kind
  (mount paths, role and policy names, bound service accounts and namespaces,
  configured roles, KV paths, identity names, and structural ACL rule fields);
  `work_item.record` (`priority`, `resolution`, `labels`, `components`,
  `fix_versions`, `parent_key`, `epic_key`, `sprint_name`, `sprint_state`,
  `subtask_keys`, `issue_links` of `WorkItemIssueLink`);
  `work_item.external_link` (`commit_sha`, `branch_name`,
  `pull_request_url`, `sanitized_url`, `repository_url`, `link_source`);
  `documentation_document` (`document_class`, `ancestors`, `space_key`,
  `version_author_id`); `documentation_section` (`heading_level`);
  `documentation_link` (`macro_type`, `anchor_text`). No Vault struct
  declares a secret value, token, lease, or credential field
  (`TestVaultStructsDeclareNoSecretValueFields`), and no work-item struct
  declares an email field.

- `securityalert/v1` mirrors eshu-sdk `factschema/v0.1.0-rc.24`
  (eshu-hq/eshu-sdk#110, core eshu-hq/eshu#12257): adds
  `security_alert.code_scanning_alert` (`CodeScanningAlert`,
  `FactKindSecurityAlertCodeScanningAlert`,
  `DecodeSecurityAlertCodeScanningAlert`,
  `EncodeSecurityAlertCodeScanningAlert`) and
  `security_alert.secret_scanning_alert` (`SecretScanningAlert`,
  `FactKindSecurityAlertSecretScanningAlert`,
  `DecodeSecurityAlertSecretScanningAlert`,
  `EncodeSecurityAlertSecretScanningAlert`, `KnownSecretValidities`,
  `KnownSecretResolutions`), both at schema `1.0.0`. Decode rejects a blank
  `repository_id`, `rule_id`, or `secret_type` as `input_invalid`. The secret
  scanning contract is metadata only: no field can carry a raw secret or
  snippet, `validity` and `resolution` are closed enums, and its decode rejects
  any undeclared payload key as `input_invalid` without echoing the value.
  Value rejections set `DecodeError.Field` to the offending key, matching the
  in-tree `invalidFieldDecodeError` contract the reducer dead letter reads.
  Adopting the secret scanning kind requires the lockstep
  `github.com/eshu-hq/eshu-sdk/collector` pin that closes the kind's root-key
  set at host admission.
- Optional, backward-compatible fields mirrored from eshu-hq/eshu-sdk#110:
  `oci_registry.image_manifest` (`annotations`, `subject`, `os`,
  `architecture`, `variant`, `created`, `licenses`, `vendor`,
  `base_image_name`, `base_image_digest`, `source_repository`,
  `source_revision`); `oci_registry.image_index` (the same provenance fields
  without the platform triple, plus `platform_manifests` of
  `PlatformManifest`); `oci_registry.image_descriptor` (`annotations`,
  `subject`, `os`, `architecture`, `variant`); `ci.run` (`workflow_id`,
  `workflow_path`, `triggering_actor`, `head_commit`, `pull_requests`,
  `referenced_workflows`); `ci.deployment_event` (`provider_repository_id`);
  `attestation.signature_verification` (`dsse_envelope_verified`,
  `verifier_identity`, `issuer`, `subject_alternative_name`,
  `rekor_log_index`, `rekor_log_id`, `rekor_integrated_time`,
  `transparency_log_verified`); `package_registry.package` (`licenses`,
  `maintainers`); `package_registry.package_version` (`licenses`,
  `attestations_present`). `ociregistryv1.ProvenanceAnnotationKeys` lists the
  standard OCI provenance annotation keys.

- `aws/v1` adds `aws_service_attempt` (`ServiceAttempt`,
  `FactKindAWSServiceAttempt`, `DecodeAWSServiceAttempt`,
  `EncodeAWSServiceAttempt`): one service collection attempt per account and
  region, with a closed `outcome` enum (`succeeded`, `degraded`, `failed`).
  Decode rejects an unknown `outcome`, or a blank `account_id`, `region`, or
  `service_kind`, as `input_invalid`. Includes canonical and `fixturepack` JSON
  Schemas and valid/invalid fixtures (Part of eshu-hq/eshu#12522).

- The NVD paging golden's expected `vulnerability.source_snapshot` payload now
  carries a real `response_digest` instead of the empty string (eshu-hq/eshu#10781,
  part of eshu-hq/eshu#9209; fixture-only, no schema change, wire
  `schema_version` stays `1.0.0`). The value is the digest the collector
  documents for a read that accepted several responses: `sha256:` plus the
  sha256 of the per-page sha256 sums joined in read order, over the golden's two
  response bodies. The golden file digest moves to
  `97e004bc53e9bede4397391323f2bc2c5e08ee4048226a9c461074b74ea19e5e`. This
  entry tags and publishes no release.

- `vulnerability.cve` declares six optional fields the vulnerability collector
  already emits, `collector_instance_id`, `source_identifier`, `descriptions`,
  `cwes`, `cvss_metrics`, and `correlation_anchors` (eshu-hq/eshu#10755, part of
  eshu-hq/eshu#9209; additive minor, no decode shim; this entry tags and
  publishes no release). Nothing is narrowed and no field becomes required:
  `advisory_id` is still the only required key, and the wire `schema_version`
  stays `1.0.0` because every older and current fact still decodes unchanged.
  Declared types follow what the NVD, CVE List, GHSA, and OSV
  envelopes write: `collector_instance_id` and `source_identifier` are strings,
  `descriptions` is a list of `{lang, value}` objects, `cvss_metrics` is an open
  object (NVD maps a version key to a list of metric objects; the CVE List maps a
  container and version key to one metric object), `correlation_anchors` is a
  list of strings, and `cwes` is a list whose elements are id strings (NVD)
  or `{"cwe_id": ...}` objects (CVE List). The `cwes` schema
  therefore declares element `type: ["string", "object"]` rather than open
  `items: true`, which the collector conformance validator cannot compile. The
  reducer still does not attach CWEs; the advisory query reads `cwes` at read
  time.

- `vulnerability.source_snapshot` gains the optional `covered_through` field
  (RFC 3339; eshu-hq/eshu#10037 S3a, additive minor, no decode shim): a
  rolling-window producer states how far its collection proved coverage, and
  the host advances the stream cursor to that instant only inside the
  generation's commit transaction. Producers that do not walk a modified
  window omit it; this entry tags and publishes no release — the satellite
  pin follows in S4.

- `vulnerability.go_call_reachability` gains five optional provenance fields,
  `scan_level`, `scan_mode`, `scanner_version`, `source_commit_sha`, and
  `trace_count` (eshu-hq/eshu#10026, part of eshu-hq/eshu#10002; additive
  minor, no decode shim; published as eshu-sdk `factschema/v0.1.0-rc.17`).
  `scan_level` (`module`, `package`, or `symbol`) says how deep the scan went,
  so a reader can tell a `symbol` scan, the only kind that can show no call path
  exists, from a shallower one; `scan_mode` is `source` or `binary`. Both are
  open strings with no schema enum. `trace_count` is how many traces the scanner
  found; `trace` carries one. A payload without the keys decodes as before, with
  nil fields, and a value of the wrong JSON type fails the decode as
  `input_invalid`. The struct documentation now states Eshu's trace order: entry
  point first, vulnerable symbol last, the reverse of govulncheck's own order,
  with `position` one `filename:line:column` string. The type documentation
  also states what a producer writes for each outcome, and ties
  `reachability_level` to `scan_level` (`import` and `module` are for package
  and module scans; a symbol scan's package-only or module-only finding is
  `not_called`, because the reducer reads `import` as reachable). Every finding
  that names a module sets `deepest_module`, including a `not_called` finding
  with an empty `trace`, because the core reducer joins on it. The finding depth
  is the deepest finding for one (advisory, module) pair: govulncheck reports an
  advisory several times as the scan deepens (module, then package, then
  function), so a producer folds all of those messages into one fact before it
  picks the level, and never takes a level from a single message. The reducer
  also needs a `go_module_evidence` row and an `affected_package` row for the
  advisory and module; without either it emits no finding for that module. The
  fixture pack's valid payload carries the new fields.

- `scanner_worker.warning` gains two optional fields, `repository_id` and
  `relative_path` (eshu-hq/eshu#10043, part of eshu-hq/eshu#10002; additive
  minor, no decode shim; published as eshu-sdk `factschema/v0.1.0-rc.17`).
  They scope a failed or partial Go reachability scan
  (`analyzer: go_reachability`) to a repository and to the go.mod file that
  failed. `relative_path` is the slash-separated go.mod file
  path relative to the repository root, byte-equal to the `relative_path` on that
  file's `go_module_evidence` rows; blank or absent means the whole repository,
  and a warning with no `repository_id` joins nothing. The file path is the
  scope, not a module path, because a finding is keyed by the vulnerable
  dependency and a scan by its go.mod file. A producer MUST put the failure class
  in `reason`, MUST leave `warning_class` as the constant
  `scanner_worker_warning`, and MUST NOT write a `go_call_reachability` fact from
  the failed scan of a go.mod it warns about; a sibling go.mod's finished scan
  still writes its facts, even for the same dependency. The type documentation
  gives the reader rule: a reachable fact wins; any other fact, or none, beside
  a joined warning is missing evidence naming the `reason`; a `module` or
  `unknown` level fact with no joined warning keeps its own state,
  `module_only` or `unknown`. The core reducer does not read this kind yet
  (eshu-hq/eshu#10043); until that lands a failed scan stays unknown.
  Neither field is required, a payload without them decodes with nil fields, and
  a value of the wrong JSON type fails the decode as `input_invalid`. The
  hand-written `EncodeScannerWorkerWarning` writes both keys when set, and a new
  reflection test fails when any `Warning` field has no encoder line. The fixture
  pack's valid payload sets every optional field so a conformance run validates
  them; it is not the shape any one producer writes. The invalid payload is
  unchanged.
- The `go_call_reachability` failed-scan guidance no longer offers a
  `reachability_level "unknown"` fact: a producer that warns for a go.mod writes
  no fact from that go.mod's failed scan; a sibling go.mod's finished scan still
  writes its facts, even for the same dependency. No schema property changes, so
  that schema's digest is unchanged.

- `vulnerability.source_snapshot` gains four optional fields, `license`,
  `attribution`, `cache_expires_at`, and `cache_mode` (eshu-hq/eshu#9958, Phase 4
  item 4.0 of eshu-hq/eshu#9209, additive minor, no decode shim; published as
  eshu-sdk `factschema/v0.1.0-rc.15`). `license` names the terms the source's
  data was collected under: an SPDX identifier such as `CC0-1.0`, a
  `LicenseRef-` identifier where the source publishes terms with no SPDX
  identifier, or `NOASSERTION` where no stated license was found. It describes
  the source, not each record, and it discloses terms without deciding access.
  `attribution` is one plain-text credit line. `cache_expires_at` and
  `cache_mode` were already written by the cache-wrapping layer but absent from
  the typed struct. A snapshot without the keys decodes as before, with nil
  fields, and a value of the wrong JSON type now fails the decode as
  `input_invalid`. The fixture pack gains `payloads/source_terms_golden.json`
  and `SourceTermsGolden()`, the per-source `license` and `attribution` for
  `osv`, `nvd`, `cisa_kev`, and `first_epss`; core and the extracted
  collector each replay it against their own snapshot builder. The NVD paging
  golden's expected `source_snapshot` payload gains the same two keys, so its
  digest moves to
  `2c7c83dcfd8905ae7eddb753268fcbb0485e2cbda37839659e9ceacb3233c76a`.

- New `aws_ssm_host_application` and `aws_ssm_host_platform` v1.0.0 kinds
  (issue #9556, accepted record #9302): one allowlisted `AWS:Application`
  inventory row per EC2 managed node per dated capture, and the platform
  observation with its provenance (`ssm_inventory` with capture time, or
  `describe_instance_information` with observation time only). Typed
  structs, decode/encode seams, JSON Schemas, fixture-pack valid/invalid
  payloads, stable-key constructors (host tuple plus capture time plus the
  canonical allowlisted row hash; host tuple plus source type), and the
  `aws_ssm_host` registry family. A new kind is an additive minor change;
  `factschema-diff` reports the schemas as new. No `vulnerability.os_package`,
  no `supply_chain_impact`, no PURL, and no image digest anywhere in the
  contracts.
- `vulnerability.source_snapshot` gains an optional `coverage_descriptor` for
  NVD: a versioned, normalized record of the explicit CVE set (trimmed, upper
  case, deduplicated, sorted), query mode and
  window, configured endpoint set, and endpoint actually used. Older snapshots
  remain valid source observations but cannot certify zero advisory coverage.
  Optional `collector_instance_id` and `result_count` fields now declare
  fields the SQL readiness reader already uses. This is an additive payload
  schema change; no external SDK release is claimed here (#9227).

- `vulnerability.cve` gains two optional fields, `status` and `replaced_by`
  (issue #9695, additive minor). `status` is the source-reported lifecycle
  status: the NVD collector writes the CVE API 2.0 `vulnStatus` verbatim, and
  the OSV collector will write `withdrawn` on a record whose `withdrawn`
  timestamp is set (#9695; the extracted collector does not emit it yet). A reducer compares it case-insensitively and treats only `rejected`
  and `withdrawn` as the source retracting the advisory; any other value, new
  or unknown, retracts nothing. `replaced_by` lists the CVE ids a source names
  as the replacement, in source order. It is filled only from structured source
  data (the CVE Record Format `cnaRejectedContainer.replacedBy`); the NVD API
  2.0 and OSV formats have no such field, so their collectors never write it. A
  fact without either key decodes as before. A value of the wrong JSON type (a
  number for `status`, a string for `replaced_by`) now fails the decode and
  quarantines the fact as `input_invalid`, where the extra key used to be
  ignored. Mirrors `github.com/eshu-hq/eshu-sdk/factschema` `v0.1.0-rc.12`.
- `vulnerability.affected_product` gains four optional fields the NVD
  collector already emitted: `source_configuration_operator`,
  `source_configuration_negate`, `source_node_operator`, and
  `source_node_negate` (issue #9696, additive minor). A nil negate flag means
  an older fact that did not carry it. Facts carry no node id, so a reducer can
  use the negate flags only to refuse an affected result; it cannot rebuild AND
  groups from the operators. A flag of the wrong JSON type now fails the decode
  and quarantines the fact as `input_invalid`. Mirrors
  `github.com/eshu-hq/eshu-sdk/factschema` `v0.1.0-rc.12`.
- `vulnerability.os_package` gains an optional `source_package` field, and
  `reducer_supply_chain_impact_finding` gains three optional evidence fields,
  `os_package_match_derivation`, `installed_package_name`, and
  `source_package` (eshu-hq/eshu#9859, additive minor). The source name is the
  installed database's Source field verbatim (`openssl` for the dpkg row
  `libssl3`); only dpkg-family rows carry one today, and a fact written before
  this field existed decodes as before with a nil field. Name stays the
  installed binary key and is never rewritten. There is deliberately no
  `source_version` field: impact is decided by vendor-advisory-source matching
  only, never by version comparison. A value of the wrong JSON type now fails
  the decode and quarantines the fact as `input_invalid`. Mirrors
  `github.com/eshu-hq/eshu-sdk/factschema` `v0.1.0-rc.13`.

- `vulnerability.affected_package` gains an optional `releases` field on each
  `AffectedRange` (eshu-hq/eshu#9806, additive minor). It names the
  operating-system release lines a range applies to as sorted, distinct,
  lowercase `<vendor>:<line>` strings (`debian:12`, `alpine:3.18`,
  `ubuntu:22.04`; a leading `Pro` segment yields the distinct `ubuntu:pro:18.04`
  tag, as the in-tree OSV converter does; the published rc.13 and rc.14
  godoc says a leading `Pro` is dropped, which is wrong). An omitted or empty value means "release unknown", never
  "every release", and a fact is tagged on every ECOSYSTEM range or on none. A
  value of the wrong JSON type now fails the decode and quarantines the fact as
  `input_invalid`. Mirrors `github.com/eshu-hq/eshu-sdk/factschema`
  `v0.1.0-rc.13`.
- `vulnerability.cve` gains three optional raw identity-edge fields,
  `aliases`, `related`, and `upstream` (eshu-hq/eshu#9954, additive minor, no
  decode shim). Each is a string array copied from the OSV record field of the
  same name; the collector trims each value, drops blanks and duplicates, and
  sorts the list, and writes the edges without interpreting them. An absent
  key, a null, and an empty list read alike. `aliases` is a symmetric identity
  edge and the only one a reducer may group advisories through. `related` is
  display-only and never groups, keys, or enriches. `upstream` is directed:
  this distro or downstream record names the upstream CVEs it repackages, and a
  reducer may pass CVE enrichment down to this record, never up. `upstream` is
  never an alias or a correlation anchor; folding it into the symmetric set
  over-merged advisory groups in osv.dev (core
  `docs/internal/design/advisory-intelligence-correlation-plan.md` section
  4.2). A fact without the keys decodes as before, with nil fields, and an
  unknown extra key is still ignored. A value of the wrong JSON type (a string,
  a number, an object, or a non-string element) now fails the decode and
  quarantines the fact as `input_invalid`, where the extra key used to be
  ignored; a conforming collector emits a string array or null. An rc.13
  reader ignores the keys, so a producer may emit them before every reader
  reads them. Mirrors `github.com/eshu-hq/eshu-sdk/factschema` `v0.1.0-rc.14`.

## [0.3.0] - 2026-10-28

Additive post-`v0.2.0` changes only — new fact kinds and optional fields,
zero breaking schema diffs against tag `sdk/go/factschema/v0.2.0`
(`bash scripts/verify-factschema-diff.sh -base-ref sdk/go/factschema/v0.2.0`
exits 0), so this stays a minor bump per the policy above.
Release-prepared in the `drive/8878-scanner-port` lane (Refs #9385); the
`sdk/go/factschema/v0.3.0` tag is NOT cut here — a maintainer cuts it per
[`RELEASING.md`](../../../RELEASING.md) after merge. This is also the
fixture-pack version — no separate fixture-pack tag exists. See
[SDK Compatibility](../../../docs/public/extend/index.md#sdk-compatibility-and-versioning) for the
version row for this release.

### Added

- New `runtimedeclaration/v1` package with `DecodeRuntimeDeclarationVersion` and
  `EncodeRuntimeDeclarationVersion` seams, a schema, and fixture-pack entries
  for `runtime_declaration.version` (issue #8815): one runtime version a
  repository declares in one file, with nine required fields, nullable version
  parts and range bounds, and a closed `spec_kind` set (`exact`, `partial`,
  `range`, `alias`, `unresolved`) that readers decode tolerantly. A new kind is
  an additive minor change; `factschema-diff` reports the schema as new.
- New `ref_overlay/v1` package with `Decode`/`Encode` seams, schemas, and
  fixture-pack entries for epic #5393 Phase 1 (contract only — no collector,
  reducer, or query consumer yet): `ref_overlay.branch_observation` (one
  deployment-referenced non-default ref with its resolution state) and
  `config_key_divergence` (one per-environment config-key divergence row
  carrying keys plus a divergence boolean only — no values, no hashes).
- `codegraph/v1` `Import` gains three optional booleans, `type_only`, `deferred`
  and `inferred` (json tags of the same names, `omitempty`). A parser sets one
  only when it is true. An additive optional field is a minor change.

### Fixed

- The `azure_tag_observation` fixture-pack examples now use complete,
  deterministic HMAC-SHA256 redaction markers. The payload schema and typed
  decode contract are unchanged.

## [0.2.0] - 2026-09-16

Additive post-`v0.1.0` changes only — 46 new schemas, zero breaking schema
diffs against tag `sdk/go/factschema/v0.1.0`
(`bash scripts/verify-factschema-diff.sh -base-ref sdk/go/factschema/v0.1.0`
exits 0), so this stays a minor bump per the policy above. See
[SDK Compatibility](../../../docs/public/extend/index.md#sdk-compatibility-and-versioning) for the
version row for this release.

### Added

- Six new typed `<family>/v1` packages with `Decode<Kind>`/`Encode<Kind>`
  seams, schemas, and fixture-pack entries: `codeowners`
  (`codeowners.ownership`), `reducerderived` (governed reducer-owned findings
  such as `reducer_supply_chain_impact_finding`,
  `reducer_aws_cloud_runtime_drift_finding`,
  `reducer_multi_cloud_runtime_drift_finding`, plus package-correlation and
  terraform-drift findings), `scannerworker` (`scanner_worker.analysis`,
  `scanner_worker.warning`), `semantic` (`semantic.code_hint`,
  `semantic.documentation_observation`), `submodule` (`submodule.pin`), and
  `vulnerabilitysuppression` (`vulnerability.suppression`, shared by VEX,
  operator-policy, and provider-dismissal producers).
- `reducer_supply_chain_impact_finding` carries the optional
  `environment_evidence` field (`map[string]string`, `omitempty`), labelling
  each name in `environments` as `deploy_event` or `declared` (issue #5426),
  plus the optional `ci_declared_artifact_digest` and `ci_declared_image_ref`
  fields holding the matched `cicd_run_correlation` deployment's own declared
  artifact identity, baked only on a strong-branch match (issue #5469). All
  three are additive-optional: a finding written before them existed still
  decodes with nil fields.
- New kinds in existing families: `vulnerability.reference` and
  `vulnerability.source_snapshot`; `aws` IAM boundary/policy/attachment/trust,
  DNS, image-reference, and warning kinds; `azure` identity-observation,
  image-reference, resource-change, and tag-observation kinds; `gcp` IAM and
  image-reference kinds; `ci.deployment_event`; Kubernetes RBAC and
  service-account-token kinds; `secrets_iam_coverage_warning`; Vault
  auth-mount, identity, and secret-engine-mount kinds; and `workitem` metadata
  extensions.
- `SchemaBytes` — embedded access to the checked-in `schema/*.json` bytes for
  one fact kind, so out-of-module conformance tests can load a committed
  schema without duplicating the schema tree the way `fixturepack` must.

### Changed

- Core Eshu now generates the adapter that maps durable internal fact envelopes
  into this module's `Envelope` for Decode calls. This does not change any
  factschema payload schema, fixture-pack artifact, or public Go API.
- Go directive `1.26.0` → `1.26.5` (toolchain floor only; no language or
  library break for consumers).

## [0.1.0] - 2026-07-06

First tagged release (`sdk/go/factschema/v0.1.0` at `92061fe39`, fetchable via
the Go module proxy; closes the scaffold started in #4567). Content below is
the module tree at that tag: 130 generated schemas, zero breaking diffs since
only the tag itself is the baseline.

### Added

- `Envelope` — the canonical fact envelope shared by every typed fact kind.
- Twenty typed `<family>/v1` packages, each with a `Decode<Kind>`/`Encode<Kind>`
  seam: `aws`, `azure`, `gcp`, `iam`, `secretsiam`, `incident` (the first family
  with dotted wire kinds, e.g. `incident_routing.applied_pagerduty_resource`),
  `cicdrun`, `codedataflow`, `codegraph`, `documentation`, `kuberneteslive`,
  `observability`, `ociregistry`, `packageregistry`, `sbom`,
  `securityalert`, `servicecatalog`, `terraformstate`, `vulnerability`, and
  `workitem`. This is an incremental migration (Contract System v1 §7); a fact
  kind without a typed struct yet still decodes through the untyped envelope
  path.
- Generated JSON Schema artifacts under `schema/<kind>.v1.schema.json` for
  every typed fact kind, produced with `invopop/jsonschema`.
- `fixturepack` subpackage — the versioned, importable payload-conformance
  artifact bundling the checked-in schemas plus one valid and one invalid
  example payload per kind, with a drift-lock test guaranteeing the embedded
  copy matches the canonical generated schema in the same commit.
- `DecodeError` classified error type (`ClassificationInputInvalid`) so a
  missing required field on decode dead-letters visibly instead of silently
  zeroing out.

## Convention for future entries

Add a new `## [Unreleased]` entry at the top of this file for every
merge-worthy change to this module — a new typed family, a schema version
bump, a fixture-pack payload change, or a decode-seam behavior change —
grouped under `### Added`, `### Changed`, `### Deprecated`, `### Removed`,
`### Fixed`, or `### Security` as needed (omit empty groups). Name the
affected fact kind(s) explicitly; "misc fixes" is not sufficient detail for a
contracts module external collectors pin against.

When a maintainer cuts a release:

1. Confirm the [schema-diff gate](../../../.github/workflows/factschema-diff.yml)
   is green against the intended base ref — it is this module's `buf breaking`
   equivalent and will catch an unbumped major before the tag is cut.
2. Rename the top `[Unreleased]` section to `[X.Y.Z] - YYYY-MM-DD` using the
   highest-severity bump any fact kind in the release needed.
3. Add a fresh empty `## [Unreleased]` section above it.
4. Tag the release commit `sdk/go/factschema/vX.Y.Z` per
   [`RELEASING.md`](../../../RELEASING.md). This is also the fixture-pack
   version — no separate fixture-pack tag exists.
