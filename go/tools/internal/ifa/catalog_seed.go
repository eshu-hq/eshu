// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
)

// The raw collector wire-kind literals (familyodu.RepositoryFactKind, familyodu.ContentFactKind,
// familyodu.ContentEntityFactKind, familyodu.FileFactKind) live in familyodu/fixturekinds.go
// beside the family fixtures that consume them.

// catalogSeed is the P1 seed set of cataloged Odùs. Every entry here is
// genuinely green: it either satisfies a payload schema (fact_kind:*) or
// produces graph evidence relationships.DiscoverEvidence resolves against a
// same-Odù repository fact (narrowed_correlation:*). Adding a fixture here
// without a matching, honestly-green specs/ifa-coverage-manifest.v1.yaml row
// would be a false-green coverage claim (see coverage_falsegreen_test.go).
var catalogSeed = []familyodu.CatalogOdu{
	kustomizeDeploysFromOdu(),
	argocdDeploysFromOdu(),
	awsPackOdu(),
	vulnPackOdu(),
	demoOrgRoundtripOdu(),
	repoDependencyConcurrencyOdu(),
	sqlFamilyOdu(),
	codeCallFamilyOdu(),
	documentationFamilyOdu(),
	familyodu.RationaleFamilyOdu(),
	CodeownersFamilyOdu(),
	SubmodulePinFamilyOdu(),
	sqlFamilyDeltaOdu(),
	deployableUnitFamilyOdu(),
	RepoDependencyFamilyOdu(),
	familyodu.InheritanceFamilyOdu(),
	familyodu.ShellExecFamilyOdu(),
	workloadDependencyFamilyOdu(),
	familyodu.SymbolRuntimeFamilyOdu(),
	// The DIRECT-materialization families (#6228). Every entry
	// above belongs to reducer.MaterializedEdgeFamilies(); these belong
	// to reducer.DirectMaterializedEdgeFamilies(). Six of them carry
	// coverage rows in specs/ifa-materialized-edge-coverage-direct.v1.yaml
	// because both live matrices drive them; workload_cloud_relationship,
	// iam_escalation, kubernetes_correlation, semantic_entity_containment,
	// security_group_sg_rule, security_group_rule_endpoint,
	// s3_external_principal_grant, and uses_service_account still carry
	// their waiver rows.
	// Being cataloged is one of the four conditions a coverage row asserts,
	// not the whole of it, so none gets a coverage row on the strength of
	// appearing here.
	familyodu.KubernetesNamespaceEnvironmentFamilyOdu(),
	familyodu.IAMInstanceProfileRoleFamilyOdu(),
	familyodu.WorkloadCloudRelationshipFamilyOdu(),
	familyodu.IAMCanAssumeFamilyOdu(),
	familyodu.IAMCanPerformFamilyOdu(),
	familyodu.IAMEscalationFamilyOdu(),
	familyodu.EC2UsesProfileFamilyOdu(),
	familyodu.S3LogsToFamilyOdu(),
	familyodu.KubernetesCorrelationFamilyOdu(),
	familyodu.SemanticEntityContainmentFamilyOdu(),
	familyodu.CloudResourceFamilyOdu(),
	familyodu.SecurityGroupReachabilityFamilyOdu(),
	familyodu.S3ExternalPrincipalGrantFamilyOdu(),
	familyodu.UsesServiceAccountFamilyOdu(),
	familyodu.AssumesIAMRoleFamilyOdu(),
	familyodu.AuthenticatesVaultRoleFamilyOdu(),
	familyodu.UsesVaultPolicyFamilyOdu(),
	familyodu.GrantsSecretReadFamilyOdu(),
	familyodu.CrossplaneSatisfiedByFamilyOdu(),
	familyodu.CloudResourceContainerImageFamilyOdu(),
	familyodu.BuiltFromFamilyOdu(),
	familyodu.DerivedFromFamilyOdu(),
	familyodu.PublishesFamilyOdu(),
	familyodu.CodeTaintEvidenceFamilyOdu(),
	familyodu.ObservabilityCoverageFamilyOdu(),
	familyodu.CodeInterprocEvidenceFamilyOdu(),
	familyodu.IncidentRoutingEvidenceFamilyOdu(),
	familyodu.RuntimeDeclarationFamilyOdu(),
	familyodu.AdvisoryGroupFamilyOdu(),
}

// awsFamilySchemaBackedKinds are the representative aws_* fact kinds
// odu:aws-pack carries with fixturepack.ValidPayload examples, proving the
// payload-schema derivation axis (design §1c) for the AWS cloud-inventory
// family. awsTagObservationKind additionally proves the schema-less
// registry-only path (cloud.AWSTagObservationFactKind carries no
// PayloadSchema) in the same Odù.
var awsFamilySchemaBackedKinds = []string{
	cloud.AWSResourceFactKind,
	cloud.AWSResourcePolicyPermissionFactKind,
	cloud.AWSSecurityGroupRuleFactKind,
	cloud.AWSWarningFactKind,
}

// awsPackOdu carries one valid fixturepack payload per representative aws_*
// fact kind, plus one registry-only (schema-less) aws_tag_observation fact.
// It has no repository fact and produces no graph evidence — it exists purely
// to prove fact_kind:* payload-schema coverage (fact_kind:aws_resource in
// specs/ifa-coverage-manifest.v1.yaml), not narrowed_correlation coverage.
func awsPackOdu() familyodu.CatalogOdu {
	factsForOdu := make([]facts.Envelope, 0, len(awsFamilySchemaBackedKinds)+1)
	for _, kind := range awsFamilySchemaBackedKinds {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			panic(fmt.Sprintf("ifa: catalog_seed odu:aws-pack: fixturepack has no valid payload example for %q", kind))
		}
		factsForOdu = append(factsForOdu, facts.Envelope{
			ScopeID:  "aws:sandbox-account",
			FactKind: kind,
			Payload:  payload,
		})
	}
	factsForOdu = append(factsForOdu, facts.Envelope{
		ScopeID:  "aws:sandbox-account",
		FactKind: cloud.AWSTagObservationFactKind,
		Payload: map[string]any{
			"resource_id": "vpc-0abc123def456",
			"key":         "env",
			"value":       "prod",
		},
	})

	return familyodu.CatalogOdu{
		Odu:    familyodu.Odu{Name: "odu:aws-pack", Facts: factsForOdu},
		Detail: "fixturepack-valid payloads for the aws_resource/aws_resource_policy_permission/aws_security_group_rule/aws_warning family, plus the schema-less aws_tag_observation registry-only kind",
	}
}

// vulnFamilySchemaBackedKinds are the schema-backed vulnerability_intelligence
// provider fact kinds odu:vuln-pack carries with fixturepack.ValidPayload
// examples, proving the payload-schema derivation axis (design §1c) for the
// vulnerability-intelligence family (epic #5462). The operator-owned
// vulnerability.suppression schema fixture and the schema-less
// vulnerability.warning kind are carried separately below so their ownership
// shapes remain explicit.
var vulnFamilySchemaBackedKinds = []string{
	chain.VulnerabilityOSPackageFactKind,
	chain.VulnerabilityCVEFactKind,
	chain.VulnerabilityAffectedPackageFactKind,
	chain.VulnerabilityAffectedProductFactKind,
	chain.VulnerabilityEPSSScoreFactKind,
	chain.VulnerabilityKnownExploitedFactKind,
	chain.VulnerabilityGoModuleEvidenceFactKind,
	chain.VulnerabilityGoCallReachabilityFactKind,
	chain.VulnerabilityReferenceFactKind,
	chain.VulnerabilitySourceSnapshotFactKind,
}

// vulnPackOdu carries one valid fixturepack payload per schema-backed
// vulnerability_intelligence fact kind, one operator-authored suppression,
// plus one registry-only (schema-less) vulnerability.warning fact. Like
// awsPackOdu it has no repository fact and produces no graph evidence — it
// exists purely to prove fact_kind:* payload-schema coverage for the 12
// vulnerability kinds
// (specs/ifa-coverage-manifest.v1.yaml), the Ifá backfill this family owns per
// epic #5462 and the #5474 coverage-backfill plan's ownership carve-out. It
// does not prove narrowed_correlation coverage.
func vulnPackOdu() familyodu.CatalogOdu {
	factsForOdu := make([]facts.Envelope, 0, len(vulnFamilySchemaBackedKinds)+2)
	for _, kind := range vulnFamilySchemaBackedKinds {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			panic(fmt.Sprintf("ifa: catalog_seed odu:vuln-pack: fixturepack has no valid payload example for %q", kind))
		}
		factsForOdu = append(factsForOdu, facts.Envelope{
			ScopeID:  "vulnerability_intelligence:scanned-image",
			FactKind: kind,
			Payload:  payload,
		})
	}
	suppressionPayload, ok := fixturepack.ValidPayload(chain.VulnerabilitySuppressionFactKind)
	if !ok {
		panic(fmt.Sprintf(
			"ifa: catalog_seed odu:vuln-pack: fixturepack has no valid payload example for %q",
			chain.VulnerabilitySuppressionFactKind,
		))
	}
	factsForOdu = append(factsForOdu, facts.Envelope{
		ScopeID:  "operator:vulnerability_suppressions",
		FactKind: chain.VulnerabilitySuppressionFactKind,
		Payload:  suppressionPayload,
	})
	factsForOdu = append(factsForOdu, facts.Envelope{
		ScopeID:  "vulnerability_intelligence:scanned-image",
		FactKind: chain.VulnerabilityWarningFactKind,
		Payload: map[string]any{
			"code":    "advisory_source_unavailable",
			"message": "advisory source temporarily unavailable during collection",
			"source":  "debian",
		},
	})

	return familyodu.CatalogOdu{
		Odu:    familyodu.Odu{Name: "odu:vuln-pack", Facts: factsForOdu},
		Detail: "fixturepack-valid provider vulnerability payloads plus the operator-owned vulnerability.suppression shape and schema-less vulnerability.warning kind",
	}
}

// kustomizeDeploysFromOdu carries a Kustomize overlay content fact in a
// "repo-deploy" source scope referencing the "repo-payments" target
// repository's "payments-service" alias, mirroring
// relationships.TestDiscoverKustomizeEvidence. relationships.DiscoverEvidence
// resolves it to a DEPLOYS_FROM edge carrying KUSTOMIZE_RESOURCE_REFERENCE
// evidence — the exact evidence_kinds filter B-12's rc-29 requires.
func kustomizeDeploysFromOdu() familyodu.CatalogOdu {
	odu := familyodu.Odu{
		Name: "odu:kustomize-deploys-from",
		Facts: []facts.Envelope{
			targetRepositoryFact(),
			{
				ScopeID:  "repo-deploy",
				FactKind: familyodu.ContentFactKind,
				Payload: map[string]any{
					"relative_path": "overlays/prod/kustomization.yaml",
					"content":       "resources:\n  - ../../payments-service/base\n",
					"parsed_file_data": map[string]any{
						"kustomize_overlays": []any{
							map[string]any{
								"bases":         []any{"../../payments-service/base"},
								"name":          "kustomization",
								"resource_refs": []any{},
								"resources":     []any{"../../payments-service/base"},
							},
						},
					},
				},
			},
		},
	}
	return familyodu.CatalogOdu{
		Odu:    odu,
		Detail: "Kustomize overlay DEPLOYS_FROM evidence resolving to the cataloged payments-service repository (rc-29's KUSTOMIZE_RESOURCE_REFERENCE filter)",
	}
}

// argocdDeploysFromOdu carries an ArgoCD Application content fact referencing
// the same "repo-payments" target, mirroring
// relationships.TestDiscoverArgoCDEvidence. It produces the same DEPLOYS_FROM
// relationship as the Kustomize Odù but with ARGOCD_APPLICATION_SOURCE
// evidence, not KUSTOMIZE_RESOURCE_REFERENCE — the deliberate false-green
// break in coverage_falsegreen_test.go.
func argocdDeploysFromOdu() familyodu.CatalogOdu {
	odu := familyodu.Odu{
		Name: "odu:argocd-deploys-from",
		Facts: []facts.Envelope{
			targetRepositoryFact(),
			{
				ScopeID:  "repo-gitops",
				FactKind: familyodu.ContentFactKind,
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "apps/payments.yaml",
					"content": "apiVersion: argoproj.io/v1alpha1\n" +
						"kind: Application\n" +
						"spec:\n" +
						"  source:\n" +
						"    repoURL: 'https://github.com/myorg/payments-service.git'\n" +
						"    targetRevision: HEAD\n",
					"parsed_file_data": map[string]any{
						"argocd_applications": []any{
							map[string]any{
								"source_repo":      "https://github.com/myorg/payments-service.git",
								"source_repos":     "https://github.com/myorg/payments-service.git",
								"source_revision":  "HEAD",
								"source_revisions": "HEAD",
							},
						},
					},
				},
			},
		},
	}
	return familyodu.CatalogOdu{
		Odu:    odu,
		Detail: "ArgoCD Application DEPLOYS_FROM evidence resolving to the same cataloged repository, carrying ARGOCD_APPLICATION_SOURCE (not KUSTOMIZE_RESOURCE_REFERENCE) evidence",
	}
}

// targetRepositoryFact is the shared "repo-payments" repository fact both
// deploy-source Odùs anchor their catalog on. Its payload satisfies
// fixturepack's repository.v1.schema.json (repo_id is the only required
// field) so ValidateOduPayloads passes it as well as RepositoryCatalog
// deriving the "payments-service" alias.
func targetRepositoryFact() facts.Envelope {
	return facts.Envelope{
		ScopeID:  "repo-payments",
		FactKind: familyodu.RepositoryFactKind,
		Payload: map[string]any{
			"repo_id":   "repo-payments",
			"name":      "payments-service",
			"repo_slug": "acme/payments-service",
		},
	}
}
