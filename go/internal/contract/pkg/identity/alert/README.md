# go/internal/contract/pkg/identity/alert

Security-alert reconciliation filter types and support-key matching over
`go/internal/contract/pkg/identity`, shared between `go/internal/storage/postgres` and
`go/internal/reducer/securityalert`.

## Exports

- `ReconciliationFactFilter` — bounded repository, package, CVE, and GHSA
  filter for active security-alert reconciliation loads.
- `SupportsKeyMatches`, `IDMatches`, `PackageIDsMatch`,
  `PackageConsumptionKeys`, `ConsumptionKeysOverlap`, `CanonicalPackageID`,
  `AdvisoryIDsMatch`, `ExtractImpactAdvisorySources`.
