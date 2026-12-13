# Impact Host Blast-Radius Package (`go/internal/query/impact/host`)

Graph-only triage implementation backing `POST /api/v0/impact/host-blast-radius`
(capability `platform_impact.host_blast_radius`), delegated from
`impact.Handler.Mount`.

## Contract Highlights

- **Strict Request Body**: Requires at least one selector (`uid`, `arn`,
  `instance_id`, or `hostname`), optional bounded `limit` (`1..50`, default `25`),
  and optional `offset` (`0..200`, default `0`); unknown JSON fields and invalid
  bounds return `400 Bad Request`.
- **Section Offset Pagination**: `page.go` reads every section with a
  window of `offset+limit` (kept at or below `scopedSectionFetchCap`, hence
  the `200` offset ceiling; a scoped read fetches up to 5x the window before
  the grant filter) and cuts the same `[offset, offset+limit)` page from every
  top-level section list. `query.offset` echoes the applied offset;
  `next_offset` and the canonical `pagination` block continue it, with
  `returned` set to the longest section page. A continuation past `200` is
  withheld. Paging runs before the size budget, so budget trimming can still
  drop rows from a page (reported through `truth.truncated`).
- **Indexed Host Resolution**: Resolves `:CloudResource` via unique/range indexes
  in deterministic order (`uid` -> `arn` -> `resource_id` -> `name`).
- **Scoped Tenant Isolation**: Empty grants short-circuit with zero graph calls
  (`TruthBasisNoBackendRead`). Scoped callers admit candidate hosts via
  `ownership.Checker`, `h.indirect_exposure_scope_id`, or an indexed
  `:ToxicCombinationFinding` probe (`WHERE f.host_uid = $uid AND f.scope_id IN $granted_scope_ids`),
  returning an indistinguishable `found: false` payload with zero section
  traversals when denied, pushing `$grant_ids` filtering into workload/Terraform
  code Cypher queries before `LIMIT`, over-fetching filtered sections, withholding
  ungranted `:ToxicCombinationFinding` rows (`"toxic_combinations"` in
  `withheld_sections`), and populating `truth.truncated` when bounded caps trip.
- **Bounded Triage Sections**: Separate indexed Cypher queries populate
  `ingress_edge` (boolean `origin_bypass_risk`), `host_posture_and_cves`
  (including `go/internal/eol`, running container images via
  `ECS Task -[:RUNS_ON]-> EC2 Instance` + `ECS Task -[:RUNS_IMAGE]-> ContainerImage`
  with `:AFFECTS` image CVEs, and `f.host_uid`-anchored `:ToxicCombinationFinding`),
  `iam_blast_radius`, `vpc_lateral_reachability` (`rule.ip_protocol`),
  `code_and_iac_ownership` (`owning_repo`, `effective_owner`,
  `terraform_hcl_handles`, `deployment_pipelines`, and `authoritative`
  separated from `heuristic_tag_candidates`),
  `forensic_log_locations` (deduplicated `LOGS_TO` sinks), and
  `active_security_findings` (active `:CloudSecurityFinding` nodes linked via
  `:AFFECTS` to the host or its attached IAM profile/roles).
- **Truth Omissions & Size Budget**: Every `NOT_OBSERVED` section emits a
  `TruthOmission` entry, nested string slices and per-image CVE slices are
  capped deterministically, and all section slices trim until the serialized
  envelope stays strictly below `256 KiB`.
