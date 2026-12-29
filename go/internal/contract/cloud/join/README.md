# go/internal/contract/cloud/join

Dependency-neutral cloud cross-scope join lookup contracts shared between
`go/internal/storage/postgres/aws/cloud` and `go/internal/reducer/cloudjoin`.

## Exports

- `DefaultECSTfstateLookupCap`, `ECSTfstateClaim`, `ECSTfstateResult`,
  `ECSTfstateLookup`.
- `SiblingTargetRequest`, `SiblingTargetScope`, `SiblingTargetSnapshot[E any]`,
  `SiblingTargetLoader[E any]`, `SiblingScopeLister`.
- `GlobalExposureTargetResult[E any]`, `CloudflareWAFRulesetResult[E any]`,
  `GlobalExposureTargetLoader[E any]`, `CloudflareWAFLoader[E any]`.
