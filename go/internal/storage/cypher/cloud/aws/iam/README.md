# Cloud AWS IAM writers

AWS IAM edge writers (`can_assume_edge_writer.go`,
`can_perform_edge_writer.go`, `escalation_edge_writer.go`,
`instance_profile_role_edge_writer.go`) and the secrets/IAM graph
writer (`secrets_graph_writer.go`) for vault-backed identity posture.

`SecretsIAMGraphWriter.WriteCloudAuthenticatesVaultRoleEdges` upserts
`CloudResource -[SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-> VaultAuthRole`
edges for exact Vault cloud bridges (AWS IAM role or user, or GCP service
account). It carries `principal_kind`, `auth_method`, and `match_basis` on the
edge. The `CloudResource` and `VaultAuthRole` endpoints are both MATCH-only
and uid-constrained, so a missing `CloudResource` is a no-op.

`SecretsIAMGraphWriter.RetractScope` is cross-scope safe and concurrency-safe:
node upserts and retracts acquire a per-node write lock (`n._scope_lock`)
before reading `n.scope_id`/`n.scope_ids`, and retract deletes only the
retracting scope's `SECRETS_IAM_*` edges first, then runs an indexed primary
`scope_id` probe followed by a secondary `scope_ids` contributing-owner probe
(deriving fallback owners from surviving same-evidence incident edges for
pre-upgrade dual-scope nodes lacking `n.scope_ids`), hands `n.scope_id` to a
remaining owner when one exists, and plain-DELETEs a `SecretsIAM*` node only
when no owner remains and `NOT EXISTS { MATCH (n)-[]-() }`. Shared nodes and
sibling-scope edges therefore survive concurrent writes and retracts in either
order and are pruned cleanly once every owner retracts.

## Consumers

- `go/cmd/reducer` constructs the IAM writers directly.
- The `edge/materialized` registry reads the IAM retract and identity
  constants directly.
