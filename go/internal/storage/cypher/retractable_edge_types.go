// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

var retractableGraphEdgeTypes = []edgetype.EdgeType{
	edgetype.AWSLambdaFunctionUsesImage,
	edgetype.Affects,
	edgetype.Aliases,
	edgetype.AllowsEgress,
	edgetype.AllowsIngress,
	edgetype.AppliedAs,
	edgetype.AppliedFromModule,
	edgetype.AtlantisDependsOn,
	edgetype.BuiltFrom,
	edgetype.Calls,
	edgetype.CanAssume,
	edgetype.CanEscalateTo,
	edgetype.CanPerform,
	edgetype.CanPerformBroad,
	edgetype.CanReachLaterally,
	edgetype.Contains,
	edgetype.CorrelatesDeployableUnit,
	edgetype.DefinesJob,
	edgetype.DependsOn,
	edgetype.DeploysFrom,
	edgetype.DerivedFrom,
	edgetype.DerivedOwnedBy,
	edgetype.DiscoversConfigIn,
	edgetype.Documents,
	// Documentation repository edges (#12263), deleted by the same three
	// documentation retracts as DOCUMENTS.
	edgetype.DocumentsRepo,
	edgetype.EvidencesRepositoryRelationship,
	edgetype.Executes,
	edgetype.ExecutesShell,
	edgetype.Explains,
	edgetype.ExposedVia,
	edgetype.ExtendsBase,
	edgetype.FrontedBy,
	edgetype.GrantsAccessTo,
	edgetype.HandlesRoute,
	edgetype.HasColumn,
	edgetype.HasDeploymentEvidence,
	edgetype.HasRole,
	edgetype.HelmValueReference,
	edgetype.Implements,
	edgetype.Imports,
	edgetype.InZone,
	edgetype.Indexes,
	edgetype.Inherits,
	edgetype.InvolvesResource,
	edgetype.Instantiates,
	edgetype.InvokesCloudAction,
	edgetype.LogsTo,
	edgetype.Manages,
	edgetype.MatchesState,
	edgetype.Migrates,
	edgetype.Needs,
	edgetype.Overrides,
	edgetype.ProvisionsDependencyFor,
	edgetype.Publishes,
	edgetype.QueriesTable,
	edgetype.ReadsCloudResource,
	edgetype.ReadsConfigFrom,
	edgetype.ReadsFrom,
	edgetype.ReadsRemoteState,
	edgetype.ReferencesTable,
	edgetype.ReconcilesFrom,
	edgetype.References,
	edgetype.ReportedWith,
	edgetype.RoutesTo,
	edgetype.RunsImage,
	edgetype.RunsIn,
	edgetype.RunsOn,
	edgetype.SatisfiedBy,
	edgetype.SecretsIamUsesServiceAccount,
	edgetype.TagCorrelatedWith,
	edgetype.TaintFlowsTo,
	edgetype.TargetsEnvironment,
	edgetype.To,
	edgetype.TracksState,
	edgetype.Triggers,
	edgetype.WritesTo,
	edgetype.Uses,
	edgetype.UsesMetaclass,
	edgetype.UsesModule,
	edgetype.UsesProfile,
	edgetype.UsesWorkflow,
	// Live Kubernetes topology intra-cluster edges (#12231), retracted by the
	// kubernetes/topology writer's per-source-label alternation sweeps.
	edgetype.MaterializesSecret,
	edgetype.MountsPVC,
	edgetype.OwnsWorkload,
	edgetype.RoutesToService,
	edgetype.ScheduledOn,
	edgetype.SelectsPod,
	edgetype.SyncsResource,
	edgetype.UsesSecretRef,
	// Live Kubernetes cross-domain bridges (#12231), retracted by the
	// kubernetes/topology writer's per-source desired-set retract.
	edgetype.BackedBy,
	edgetype.BindsLiveWorkload,
	edgetype.ReadsRemoteSecret,
}

// RetractableEdgeTypes returns the sorted, de-duplicated set of graph
// relationship types the static canonical and reducer edge retract paths can
// remove.
//
// It is the lockstep source of truth for replay depth coverage (#4370): the
// replay-coverage gate requires a delta/tombstone replay scenario for every
// retractable edge type, and a lockstep test keeps
// specs/replay-depth-requirements.v1.yaml byte-equal to this set.
func RetractableEdgeTypes() []string {
	seen := make(map[string]struct{}, len(retractableGraphEdgeTypes)+len(correlationPackRetractEdgeTypes))
	for _, edgeType := range retractableGraphEdgeTypes {
		seen[string(edgeType)] = struct{}{}
	}
	for _, edgeType := range correlationPackRetractEdgeTypes {
		seen[string(edgeType)] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for edgeType := range seen {
		out = append(out, edgeType)
	}
	sort.Strings(out)
	return out
}
