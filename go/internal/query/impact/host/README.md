# Impact Host Blast-Radius Package (`go/internal/query/impact/host`)

Graph-only triage implementation backing `POST /api/v0/impact/host-blast-radius`
(capability `platform_impact.host_blast_radius`), delegated from
`impact.Handler.Mount`.

## Contract Highlights

- **Strict Request Body**: Requires at least one selector (`uid`, `arn`,
  `instance_id`, or `hostname`) and optional bounded `limit` (`1..50`, default `25`);
  unknown JSON fields and invalid bounds return `400 Bad Request`.
- **Indexed Host Resolution**: Resolves `:CloudResource` via unique/range indexes
  in deterministic order (`uid` -> `arn` -> `resource_id` -> `name`).
- **Scoped Tenant Isolation**: Empty grants short-circuit with zero graph calls
  (`TruthBasisNoBackendRead`). Scoped callers admit hosts via `host.scope_id`
  or `ownership.Checker`, returning an indistinguishable `found: false` payload
  with zero section traversals when denied, and filtering lateral peers plus code/IaC
  ownership links with `scoped: true` and `withheld_sections`.
- **Six Bounded Triage Sections**: Separate indexed Cypher queries populate
  `ingress_edge`, `host_posture_and_cves` (including `go/internal/eol` and
  `:ToxicCombinationFinding`), `iam_blast_radius`, `vpc_lateral_reachability`,
  `code_and_iac_ownership` (`authoritative` separated from `heuristic_tag_candidates`),
  and `forensic_log_locations` (`LOGS_TO`).
- **Truth Omissions & Size Budget**: Every `NOT_OBSERVED` section emits a
  `TruthOmission` entry, and envelopes stay strictly below `256 KiB`.
