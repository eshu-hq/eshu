# go/internal/contract/secrets/iam

Dependency-neutral secrets/IAM contracts shared between
`go/internal/storage/postgres` and `go/internal/reducer/secretsiam`.

## Exports

- `SecretsIAMEndpointNotReadyFailureClass` — non-counting retry class for
  cross-scope endpoint readiness misses.
- `GraphProjectionFollowUpWriter` — follow-up work-item enqueue interface.
- `SecretsIAMTrustChainLoadStats` — bounded evidence load statistics.
