# version

Deterministic version comparison, advisory range evaluation, PURL/CPE 2.3
identity and version-bound matching, OS release-line narrowing, and remediation
builders.

## Ownership

- Ecosystem comparators and range evaluators: OSV SemVer and Go modules
  (`ranges.go`, `range_events.go`, `go_module_match.go`, `comparator_range.go`),
  Maven (`maven.go`), PyPI (`pypi.go`, `pypi_specifier.go`), NuGet (`nuget.go`),
  RubyGems (`rubygems.go`, `rubygems_requirements.go`, `rubygems_match.go`),
  Composer (`composer.go`, `composer_constraints.go`), APK (`apk.go`), dpkg
  (`dpkg.go`), and RPM (`rpm.go`).
- OS distribution release-line and package identity matching:
  `os_advisory_release.go`, `os_advisory_unlisted.go`, `os_package_identity.go`.
- SBOM PURL and NVD CPE 2.3 version-range evaluation: `purl_match.go`,
  `cpe_suffix.go`, `sbom_decision.go`.
- Remediation builders: `remediation*.go` (`BuildSupplyChainImpactRemediation`).

## Dependencies

Tier 3 subpackage under `go/internal/reducer/supplychain`: depends on `finding`
and shared model/identity packages; imports no database, loader, or writer code.
