# Cloud AWS IAM writers

AWS IAM edge writers (`can_assume_edge_writer.go`,
`can_perform_edge_writer.go`, `escalation_edge_writer.go`,
`instance_profile_role_edge_writer.go`) and the secrets/IAM graph
writer (`secrets_graph_writer.go`) for vault-backed identity posture.

`SecretsIAMGraphWriter.WriteCloudAuthenticatesVaultRoleEdges` (#12263) upserts
`CloudResource -[SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-> VaultAuthRole`
edges for exact Vault cloud bridges (AWS IAM role or user, or GCP service
account). It carries `principal_kind`, `auth_method`, and `match_basis` on the
edge. The `CloudResource` and `VaultAuthRole` endpoints are both MATCH-only
and uid-constrained, so a missing `CloudResource` is a no-op. The scoped
`VaultAuthRole` retract removes these edges with the node.

## Consumers

- `go/cmd/reducer` constructs the IAM writers directly.
- The `edge/materialized` registry reads the IAM retract and identity
  constants directly.
