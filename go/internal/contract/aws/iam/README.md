# go/internal/contract/aws/iam

Dependency-neutral AWS IAM CAN_PERFORM cross-scope target lookup contracts
shared between `go/internal/storage/postgres/iamcantargets` and
`go/internal/reducer/iamcan`.

## Exports

- `CrossScopeTarget`, `CrossScopeTargetRequest`, `CrossScopeTargetScope`,
  `CrossScopeTargetSnapshot[E any]`, `CrossScopeTargetLoader[E any]`.
