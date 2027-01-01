# Cloud AWS IAM writers

AWS IAM edge writers (`can_assume_edge_writer.go`,
`can_perform_edge_writer.go`, `escalation_edge_writer.go`) and the
secrets/IAM graph writer (`secrets_graph_writer.go` and
`secrets_graph_cypher.go`) for vault-backed identity posture. IAM
instance-profile `HAS_ROLE` edges write through `storage/cypher/generic` via
declarative correlation rule packs.

`SecretsIAMGraphWriter.WriteCloudAuthenticatesVaultRoleEdges` upserts
`CloudResource -[SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-> VaultAuthRole`
edges for exact Vault cloud bridges (AWS IAM role or user, or GCP service
account). It carries `principal_kind`, `auth_method`, and `match_basis` on the
edge. The `CloudResource` and `VaultAuthRole` endpoints are both MATCH-only
and uid-constrained, so a missing `CloudResource` is a no-op.

`SecretsIAMGraphWriter.RetractScope` is cross-scope safe, concurrency-safe, and
fully index-anchored: node upserts and retracts acquire a per-node write lock
(`n._scope_lock`) before reading `n.scope_id`/`n.scope_ids`. Retract runs in
three indexed phases with zero full scans: (1) edge-anchored endpoint ownership
releases over the five `SECRETS_IAM_*` relationship `scope_id` indexes (handling
secondary owners and scope-retirement-demoted nodes whose `n.scope_id` is NULL),
(2) indexed deletes of only the retracting scope's `SECRETS_IAM_*` edges, and
(3) indexed primary `secrets_iam_*_scope_id` node prunes (deriving fallback
owners from surviving same-evidence incident edges for pre-upgrade dual-scope
nodes lacking `n.scope_ids`) that plain-`DELETE` a `SecretsIAM*` node only when
no owner remains and `NOT EXISTS { MATCH (n)-[]-() }`. Shared nodes with edges
from each owning scope survive concurrent writes and retracts in either order
and prune cleanly once every owner retracts; because secondary-owner discovery
is edge-anchored (zero label scans), an edgeless secondary owner converges once
its own primary-owner retract runs after handoff.

## Consumers

- `go/cmd/reducer` constructs the IAM writers directly.
- The `edge/materialized` registry reads the IAM retract and identity
  constants directly.
