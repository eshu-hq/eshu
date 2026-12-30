// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"time"

	factloadcontract "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

// BoolPtr returns a pointer to value, for optional payload fields. It is
// the supplychain twin of the same-named helper in the reducer root
// (correlation_root_test_doubles_test.go) and correlation's source_test.go,
// kept so the supplychain suites build *bool fields without importing
// another suite (issue #6061).
func BoolPtr(value bool) *bool {
	return &value
}

// CrossScopeAffectedPURL is the canonical cross-scope affected package URL (npm lodash).
const CrossScopeAffectedPURL = "pkg:npm/lodash"

// CrossScopeAffectedPackageID is the canonical cross-scope affected package id (npm lodash).
const CrossScopeAffectedPackageID = "npm://registry.npmjs.org/lodash"

// DepRow is one git dependency row on path pinning name at version.
func DepRow(factID, path, name, version string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      "content_entity",
		StableFactKey: "entity:" + path + ":" + name,
		SourceRef:     facts.Ref{SourceSystem: "git"},
		Payload: map[string]any{
			"entity_type":   "Variable",
			"entity_name":   name,
			"repo_id":       "repository:r_checkout",
			"relative_path": path,
			"entity_metadata": map[string]any{
				"config_kind": "dependency", "package_manager": "npm", "value": version, "lockfile": true,
			},
		},
	}
}

// MavenConsumptionFact builds a reducer_package_consumption_correlation
// fixture for one Maven coordinate observed by a repository manifest.
func MavenConsumptionFact(factID, packageID, repositoryID, observedVersion string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: correlation.PackageConsumptionFactKind,
		Payload: map[string]any{
			"package_id":       packageID,
			"repository_id":    repositoryID,
			"observed_version": observedVersion,
		},
	}
}

// NuGetLockfileConsumptionFactWithChain builds a NuGet lockfile package-consumption fact carrying its dependency chain.
func NuGetLockfileConsumptionFactWithChain(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
	dependencyPath []string,
	dependencyDepth int,
	directDependency bool,
) facts.Envelope {
	envelope := PackageConsumptionFactWithChain(
		factID,
		packageID,
		repositoryID,
		dependencyRange,
		dependencyPath,
		dependencyDepth,
		directDependency,
	)
	envelope.Payload["lockfile"] = true
	return envelope
}

// PackageConsumptionCorrelationEnvelope builds a package-consumption
// correlation fact envelope. Its twin of the same name lives in the reducer
// root (security_alert_test_fixtures_test.go) for the staying tests; this
// copy serves the moved supplychain tests across the root/core seam
// (issue #6061). The bodies are identical by construction, and must stay
// that way.
func PackageConsumptionCorrelationEnvelope(factID string, repoID string, packageID string, relativePath string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      repoID,
		GenerationID: "generation-1",
		FactKind:     correlation.PackageConsumptionFactKind,
		ObservedAt:   time.Date(2026, 5, 23, 11, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"repository_id": repoID,
			"package_id":    packageID,
			"relative_path": relativePath,
			"outcome":       "exact",
		},
	}
}

// PackageConsumptionFactWithChain builds a package-consumption fact carrying the given dependency chain.
func PackageConsumptionFactWithChain(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
	dependencyPath []string,
	dependencyDepth int,
	directDependency bool,
) facts.Envelope {
	payloadPath := make([]any, 0, len(dependencyPath))
	for _, item := range dependencyPath {
		payloadPath = append(payloadPath, item)
	}
	envelope := PackageConsumptionFactWithRange(factID, packageID, repositoryID, dependencyRange)
	envelope.Payload["dependency_path"] = payloadPath
	envelope.Payload["dependency_depth"] = dependencyDepth
	envelope.Payload["direct_dependency"] = directDependency
	return envelope
}

// PackageConsumptionFactWithRange builds a package-consumption fact for one package at one consumed version.
func PackageConsumptionFactWithRange(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: correlation.PackageConsumptionFactKind,
		Payload: map[string]any{
			"package_id":        packageID,
			"relationship_kind": "consumption",
			"repository_id":     repositoryID,
			"dependency_range":  dependencyRange,
			"canonical_writes":  1,
			"evidence_fact_ids": []any{"manifest-lock-1"},
		},
	}
}

// PackageManifestDependencyFactWithMetadata builds a content-entity manifest
// dependency fact envelope. Its twins of the same name live in the reducer
// root (correlation_root_test_doubles_test.go) for the staying tests and in
// packages/correlation/source_test.go for the moved correlation tests; this
// copy serves the moved supplychain tests across the root/core seam
// (issue #6061). The bodies are identical by construction apart from the
// leaf-qualified fact-kind const, and must stay that way.
func PackageManifestDependencyFactWithMetadata(
	repositoryID string,
	repositoryName string,
	relativePath string,
	dependencyName string,
	packageManager string,
	dependencyRange string,
	observedAt time.Time,
	metadata map[string]any,
) facts.Envelope {
	metadata["config_kind"] = "dependency"
	metadata["package_manager"] = packageManager
	metadata["value"] = dependencyRange
	if _, ok := metadata["section"]; !ok {
		metadata["section"] = "dependencies"
	}
	return facts.Envelope{
		FactID:        "manifest-dep:" + repositoryID + ":" + dependencyName,
		FactKind:      factloadcontract.FactKindContentEntity,
		ObservedAt:    observedAt,
		IsTombstone:   false,
		SourceRef:     facts.Ref{SourceSystem: "git"},
		StableFactKey: "content_entity:" + repositoryID + ":" + dependencyName,
		Payload: map[string]any{
			"repo_id":         repositoryID,
			"relative_path":   relativePath,
			"entity_type":     "Variable",
			"entity_name":     dependencyName,
			"entity_metadata": metadata,
			"repo_name":       repositoryName,
		},
	}
}

// PackageSourceRepositoryFact builds a repository fact envelope. Its twins of
// the same name live in the reducer root (correlation_root_test_doubles_test.go)
// and packages/correlation/source_test.go; this copy serves the moved
// supplychain tests across the root/core seam (issue #6061). The bodies are
// identical by construction, and must stay that way.
func PackageSourceRepositoryFact(
	repositoryID string,
	repositoryName string,
	remoteURL string,
	tombstone bool,
	observedAt time.Time,
) facts.Envelope {
	return facts.Envelope{
		FactKind:      factloadcontract.FactKindRepository,
		ObservedAt:    observedAt,
		IsTombstone:   tombstone,
		StableFactKey: "repository:" + repositoryID,
		Payload: map[string]any{
			"graph_id":   repositoryID,
			"name":       repositoryName,
			"remote_url": remoteURL,
		},
	}
}

// SecurityAlertEnvelope builds a provider security-alert fact envelope. Its
// twins of the same name live in the reducer root
// (security_alert_test_fixtures_test.go) for the staying tests and in the
// securityalert suite; this copy serves the moved supplychain tests across
// the root/core seam (issue #6061). The bodies are identical by construction,
// and must stay that way.
func SecurityAlertEnvelope(factID string, repoID string, payload map[string]any) facts.Envelope {
	payload["repository_id"] = repoID
	return facts.Envelope{
		FactID:           factID,
		ScopeID:          repoID,
		GenerationID:     "generation-1",
		FactKind:         facts.SecurityAlertRepositoryAlertFactKind,
		SchemaVersion:    facts.SecurityAlertSchemaVersionV1,
		SourceConfidence: facts.SourceConfidenceReported,
		ObservedAt:       time.Date(2026, 5, 23, 10, 0, 0, 0, time.UTC),
		Payload:          payload,
	}
}

// SecurityAlertEnvelopeMissingRepositoryID builds a
// security_alert.repository_alert envelope whose payload deliberately omits
// the required repository_id identity anchor, so the typed decode seam
// dead-letters it as input_invalid. It intentionally does NOT route through
// SecurityAlertEnvelope, which always stamps repository_id. Twin of the
// reducer root's security_alert_test_fixtures_test.go helper for the moved
// input-invalid tests (issue #6061).
func SecurityAlertEnvelopeMissingRepositoryID(factID string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		ScopeID:          "security-alert:github:acme/api",
		GenerationID:     "generation-1",
		FactKind:         facts.SecurityAlertRepositoryAlertFactKind,
		SchemaVersion:    facts.SecurityAlertSchemaVersionV1,
		SourceConfidence: facts.SourceConfidenceReported,
		ObservedAt:       time.Date(2026, 5, 23, 10, 0, 0, 0, time.UTC),
		Payload:          payload,
	}
}

// StringSliceContains reports whether values contains want. Twins of the
// same name live in the reducer root
// (container_image_identity_root_test_doubles_test.go) and the cicdrun and
// containerimage suites; each keeps its own copy across the package seams
// (issue #6061).
func StringSliceContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// VulnerabilityAffectedPackageRangeFact builds a vulnerability.affected_package
// fixture. advisory_id is set equal to cveID: every real collector source
// always sets it, so a fixture without it was never realistic collector
// output.
func VulnerabilityAffectedPackageRangeFact(
	factID string,
	cveID string,
	packageID string,
	ecosystem string,
	name string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":       cveID,
			"advisory_id":  cveID,
			"package_id":   packageID,
			"ecosystem":    ecosystem,
			"package_name": name,
			"fixed_versions": []any{
				fixedVersion,
			},
			"affected_ranges": []any{
				map[string]any{
					"type": "SEMVER",
					"events": []any{
						map[string]any{"introduced": "0"},
						map[string]any{"fixed": fixedVersion},
					},
				},
			},
		},
	}
}
