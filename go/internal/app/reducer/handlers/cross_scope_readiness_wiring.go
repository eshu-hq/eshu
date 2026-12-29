// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	awscloud "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/iamcantargets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// awsRelationshipCrossScopeTargetsFor wires the #12221 same-(account_id, region)
// sibling-scope target loader over active Postgres generations.
func AWSRelationshipCrossScopeTargetsFor(database db.Queryer) cloudjoin.SiblingTargetLoader {
	return &awscloud.RelationshipTargetStore{DB: database}
}

// globalExposureTargetsFor wires the #12305 committed aws-global CloudFront and
// WAFv2 target loader over Postgres.
func GlobalExposureTargetsFor(database db.Queryer) cloudjoin.GlobalExposureTargetLoader {
	if database == nil {
		return nil
	}
	return &awscloud.RelationshipTargetStore{DB: database}
}

// cloudflareWAFFor wires the #12305 active cloudflare_waf_ruleset loader over
// Postgres.
func CloudflareWAFFor(database db.Queryer) cloudjoin.CloudflareWAFLoader {
	if database == nil {
		return nil
	}
	return &awscloud.RelationshipTargetStore{DB: database}
}

// ecsBindingTfstateLookupFor wires the #12221 bounded active
// terraform_state_resource store for aws_ecs_service bindings.
func ECSBindingTfstateLookupFor(database db.Queryer) cloudjoin.ECSTfstateLookup {
	if database == nil {
		return nil
	}
	store := awscloud.NewECSTfstateStore(database, 0)
	if execQueryer, ok := database.(db.ExecQueryer); ok {
		store.BackendResolver = tfstatebackend.NewResolver(postgres.TerraformDriftOverlay{
			Store:  postgres.NewFactStore(execQueryer),
			Caller: pgtfstate.TerraformBackendCallerReducer,
		})
	} else {
		store.BackendResolver = tfstatebackend.NewResolver(pgtfstate.PostgresTerraformBackendQuery{DB: database, Caller: pgtfstate.TerraformBackendCallerReducer})
	}
	return store
}

// iamCanPerformCrossScopeTargetsFor wires the #6785 / #12027 CAN_PERFORM
// cross-scope target store: candidate-scope readiness and batched exact-ARN
// fact reads pinned to each sibling scope's active generation directly over DB.
func iamCanPerformCrossScopeTargetsFor(database db.Queryer) iamcan.CrossScopeTargetLoader {
	return iamcantargets.Store{DB: database}
}

// WorkloadInstanceExistenceFor wires the #6785 USES readiness gate's
// graph-backed WorkloadInstance existence lookup.
func WorkloadInstanceExistenceFor(graphReader readport.GraphQuery) workloadinstance.ExistenceLookup {
	return workloadinstance.GraphExistenceLookup{Graph: graphReader}
}

// ProvenanceWorkloadsFor wires the graph-backed provenance workload lookup,
// returning nil when graphReader is nil.
func ProvenanceWorkloadsFor(graphReader readport.GraphQuery) workloadinstance.ProvenanceWorkloadLookup {
	if graphReader == nil {
		return nil
	}
	return workloadinstance.GraphProvenanceWorkloadLookup{Graph: graphReader}
}

// ProvenanceInstanceWriterFor wires the Cypher-backed provenance instance
// writer, returning nil when cypherExec is nil.
func ProvenanceInstanceWriterFor(
	cypherExec workloadinstance.CypherExecutor,
	graphReader readport.GraphQuery,
) workloadinstance.ProvenanceInstanceWriter {
	if cypherExec == nil {
		return nil
	}
	return workloadinstance.CypherProvenanceInstanceWriter{
		Executor: cypherExec,
		Graph:    graphReader,
	}
}

// readinessWaitsFor wires the #6785 (scope, domain) readiness-wait ledger the
// CAN_PERFORM and USES handlers share.
func readinessWaitsFor(database db.ExecQueryer) crossscope.ReadinessWaitLedger {
	return wait.Store{DB: database}
}
