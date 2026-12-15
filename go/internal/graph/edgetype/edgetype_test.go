// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

import "testing"

// TestEdgeTypeStringParity pins every registered edge type to its exact
// historical Cypher relationship-type string. A failure here means a constant
// was renamed away from the byte-identical graph-wire contract, which would
// silently break stored edges and every reader that matches the old type.
func TestEdgeTypeStringParity(t *testing.T) {
	want := map[EdgeType]string{
		AffectedBy:                         "AFFECTED_BY",
		Affects:                            "AFFECTS",
		AWSLambdaFunctionUsesImage:         "AWS_lambda_function_uses_image",
		Aliases:                            "ALIASES",
		AllowsEgress:                       "ALLOWS_EGRESS",
		AllowsIngress:                      "ALLOWS_INGRESS",
		AppliedAs:                          "APPLIED_AS",
		AppliedFromModule:                  "APPLIED_FROM_MODULE",
		AtlantisDependsOn:                  "ATLANTIS_DEPENDS_ON",
		BuiltFrom:                          "BUILT_FROM",
		Calls:                              "CALLS",
		CanAssume:                          "CAN_ASSUME",
		CanEscalateTo:                      "CAN_ESCALATE_TO",
		CanPerform:                         "CAN_PERFORM",
		CanPerformBroad:                    "CAN_PERFORM_BROAD",
		CanReachLaterally:                  "CAN_REACH_LATERALLY",
		Contains:                           "CONTAINS",
		CorrelatesDeployableUnit:           "CORRELATES_DEPLOYABLE_UNIT",
		DeclaresCodeowner:                  "DECLARES_CODEOWNER",
		DeclaresDependency:                 "DECLARES_DEPENDENCY",
		DeclaresRuntime:                    "DECLARES_RUNTIME",
		Defines:                            "DEFINES",
		DefinesJob:                         "DEFINES_JOB",
		DependsOn:                          "DEPENDS_ON",
		DependsOnPackage:                   "DEPENDS_ON_PACKAGE",
		DeploymentSource:                   "DEPLOYMENT_SOURCE",
		DeploysFrom:                        "DEPLOYS_FROM",
		DerivedFrom:                        "DERIVED_FROM",
		DerivedOwnedBy:                     "DERIVED_OWNED_BY",
		DiscoversConfigIn:                  "DISCOVERS_CONFIG_IN",
		Documents:                          "DOCUMENTS",
		EvidencesRepositoryRelationship:    "EVIDENCES_REPOSITORY_RELATIONSHIP",
		Executes:                           "EXECUTES",
		ExecutesShell:                      "EXECUTES_SHELL",
		Explains:                           "EXPLAINS",
		ExposedVia:                         "EXPOSED_VIA",
		ExposesEndpoint:                    "EXPOSES_ENDPOINT",
		ExtendsBase:                        "EXTENDS_BASE",
		FrontedBy:                          "FRONTED_BY",
		GrantsAccessTo:                     "GRANTS_ACCESS_TO",
		HandlesRoute:                       "HANDLES_ROUTE",
		HasAppliedRouting:                  "HAS_APPLIED_ROUTING",
		HasArtifact:                        "HAS_ARTIFACT",
		HasColumn:                          "HAS_COLUMN",
		HasDeploymentEvidence:              "HAS_DEPLOYMENT_EVIDENCE",
		HasIntendedRouting:                 "HAS_INTENDED_ROUTING",
		HasLiveRouting:                     "HAS_LIVE_ROUTING",
		HasParameter:                       "HAS_PARAMETER",
		HasRegistryEvent:                   "HAS_REGISTRY_EVENT",
		HasRole:                            "HAS_ROLE",
		HasTaintEvidence:                   "HAS_TAINT_EVIDENCE",
		HasVersion:                         "HAS_VERSION",
		HelmValueReference:                 "HELM_VALUE_REFERENCE",
		Implements:                         "IMPLEMENTS",
		Imports:                            "IMPORTS",
		InZone:                             "IN_ZONE",
		Indexes:                            "INDEXES",
		Inherits:                           "INHERITS",
		InstanceOf:                         "INSTANCE_OF",
		Instantiates:                       "INSTANTIATES",
		InvokesCloudAction:                 "INVOKES_CLOUD_ACTION",
		InvolvesResource:                   "INVOLVES_RESOURCE",
		LogsTo:                             "LOGS_TO",
		Manages:                            "MANAGES",
		MapsToTable:                        "MAPS_TO_TABLE",
		MatchesState:                       "MATCHES_STATE",
		Migrates:                           "MIGRATES",
		Needs:                              "NEEDS",
		Overrides:                          "OVERRIDES",
		PinsSubmodule:                      "PINS_SUBMODULE",
		ProvisionsDependencyFor:            "PROVISIONS_DEPENDENCY_FOR",
		ProvisionsPlatform:                 "PROVISIONS_PLATFORM",
		Publishes:                          "PUBLISHES",
		QueriesTable:                       "QUERIES_TABLE",
		ReadsCloudResource:                 "READS_CLOUD_RESOURCE",
		ReadsConfigFrom:                    "READS_CONFIG_FROM",
		ReadsFrom:                          "READS_FROM",
		ReadsRemoteState:                   "READS_REMOTE_STATE",
		ReconcilesFrom:                     "RECONCILES_FROM",
		References:                         "REFERENCES",
		ReferencesTable:                    "REFERENCES_TABLE",
		ReportedWith:                       "REPORTED_WITH",
		RepoContains:                       "REPO_CONTAINS",
		RoutesTo:                           "ROUTES_TO",
		RunsImage:                          "RUNS_IMAGE",
		RunsIn:                             "RUNS_IN",
		RunsOn:                             "RUNS_ON",
		SameName:                           "SAME_NAME",
		SatisfiedBy:                        "SATISFIED_BY",
		SecretsIamAssumesIamRole:           "SECRETS_IAM_ASSUMES_IAM_ROLE",
		SecretsIamAuthenticatesToVaultRole: "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE",
		SecretsIamGrantsSecretRead:         "SECRETS_IAM_GRANTS_SECRET_READ",
		SecretsIamUsesServiceAccount:       "SECRETS_IAM_USES_SERVICE_ACCOUNT",
		SecretsIamUsesVaultPolicy:          "SECRETS_IAM_USES_VAULT_POLICY",
		TagCorrelatedWith:                  "TAG_CORRELATED_WITH",
		TaintFlowsTo:                       "TAINT_FLOWS_TO",
		TargetsEnvironment:                 "TARGETS_ENVIRONMENT",
		To:                                 "TO",
		TracksState:                        "TRACKS_STATE",
		Triggers:                           "TRIGGERS",
		WritesTo:                           "WRITES_TO",
		TriggersOn:                         "TRIGGERS_ON",
		Uses:                               "USES",
		UsesMetaclass:                      "USES_METACLASS",
		UsesModule:                         "USES_MODULE",
		UsesProfile:                        "USES_PROFILE",
		UsesWorkflow:                       "USES_WORKFLOW",
		BackedBy:                           "BACKED_BY",
		BindsLiveWorkload:                  "BINDS_LIVE_WORKLOAD",
		MaterializesSecret:                 "MATERIALIZES_SECRET",
		MountsPVC:                          "MOUNTS_PVC",
		OwnsWorkload:                       "OWNS_WORKLOAD",
		ReadsRemoteSecret:                  "READS_REMOTE_SECRET",
		RoutesToService:                    "ROUTES_TO_SERVICE",
		ScheduledOn:                        "SCHEDULED_ON",
		SelectsPod:                         "SELECTS_POD",
		SyncsResource:                      "SYNCS_RESOURCE",
		UsesSecretRef:                      "USES_SECRET_REF",
		AffectsService:                     "AFFECTS_SERVICE",
		CorrelatedChange:                   "CORRELATED_CHANGE",
		DependsOnService:                   "DEPENDS_ON_SERVICE",
		DocumentedIn:                       "DOCUMENTED_IN",
		EscalatesVia:                       "ESCALATES_VIA",
		LogsFor:                            "LOGS_FOR",
		MonitorsCloudResource:              "MONITORS_CLOUD_RESOURCE",
		MonitorsWorkload:                   "MONITORS_WORKLOAD",
		ObservesNamespace:                  "OBSERVES_NAMESPACE",
		ObservesWorkload:                   "OBSERVES_WORKLOAD",
		ObservedCalls:                      "OBSERVED_CALLS",
		OwnedByRepo:                        "OWNED_BY_REPO",
		PagesService:                       "PAGES_SERVICE",
		QueriesDatasource:                  "QUERIES_DATASOURCE",
		RoutesToSchedule:                   "ROUTES_TO_SCHEDULE",
		SupportsWorkload:                   "SUPPORTS_WORKLOAD",
		TracesWorkload:                     "TRACES_WORKLOAD",
		TriggeredByRule:                    "TRIGGERED_BY_RULE",
		TriggeredByFinding:                 "TRIGGERED_BY_FINDING",
		AffectedByImage:                    "AFFECTED_BY_IMAGE",
		AffectedByWorkload:                 "AFFECTED_BY_WORKLOAD",
		ContainsComponent:                  "CONTAINS_COMPONENT",
		DeployedToEnvironment:              "DEPLOYED_TO_ENVIRONMENT",
		FlagsRepository:                    "FLAGS_REPOSITORY",
		HasAttestation:                     "HAS_ATTESTATION",
		HasSBOM:                            "HAS_SBOM",
		ProducesImage:                      "PRODUCES_IMAGE",
		ReferencesAdvisory:                 "REFERENCES_ADVISORY",
		RunsPipeline:                       "RUNS_PIPELINE",
		LinkedToRepo:                       "LINKED_TO_REPO",
		ChildOf:                            "CHILD_OF",
		Blocks:                             "BLOCKS",
		RelatesTo:                          "RELATES_TO",
		TrackedBy:                          "TRACKED_BY",
		DocumentsRepo:                      "DOCUMENTS_REPO",
		ReferencesWorkItem:                 "REFERENCES_WORK_ITEM",
	}

	for got, str := range want {
		if string(got) != str {
			t.Errorf("edge type constant = %q, want %q", string(got), str)
		}
	}

	if len(want) != len(registered) {
		t.Errorf("parity table has %d entries, registry has %d; keep them in lockstep", len(want), len(registered))
	}
	for _, e := range registered {
		if _, ok := want[e]; !ok {
			t.Errorf("registered edge type %q is missing from the parity table", string(e))
		}
	}
}

// TestRegistryNoDuplicates guards against the same edge-type string appearing
// twice in the registry, which would mask a missing or misnamed constant.
func TestRegistryNoDuplicates(t *testing.T) {
	seen := make(map[EdgeType]struct{}, len(registered))
	for _, e := range registered {
		if _, dup := seen[e]; dup {
			t.Errorf("duplicate edge type in registry: %q", string(e))
		}
		seen[e] = struct{}{}
	}
}

// TestIsRegistered verifies membership behavior for known and unknown strings.
func TestIsRegistered(t *testing.T) {
	if !IsRegistered("DEPENDS_ON") {
		t.Error("IsRegistered(DEPENDS_ON) = false, want true")
	}
	if !IsRegistered("FRONTED_BY") {
		t.Error("IsRegistered(FRONTED_BY) = false, want true")
	}
	if !IsRegistered("ROUTES_TO") {
		t.Error("IsRegistered(ROUTES_TO) = false, want true")
	}
	if IsRegistered("NOT_A_REAL_EDGE_TYPE") {
		t.Error("IsRegistered(NOT_A_REAL_EDGE_TYPE) = true, want false")
	}
	if IsRegistered("") {
		t.Error("IsRegistered(\"\") = true, want false")
	}
}

// TestAllReturnsCopy ensures All cannot be used to mutate the backing slice.
func TestAllReturnsCopy(t *testing.T) {
	a := All()
	if len(a) != len(registered) {
		t.Fatalf("All() len = %d, want %d", len(a), len(registered))
	}
	if len(a) > 0 {
		a[0] = "MUTATED"
		if registered[0] == "MUTATED" {
			t.Error("All() exposed the backing registered slice")
		}
	}
}
