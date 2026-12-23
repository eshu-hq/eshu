// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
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
func awsRelationshipCrossScopeTargetsFor(database db.Queryer) cloudjoin.SiblingTargetLoader {
	return &awscloud.RelationshipTargetStore{DB: database}
}

// globalExposureTargetsFor wires the #12305 committed aws-global CloudFront and
// WAFv2 target loader over Postgres.
func globalExposureTargetsFor(database db.Queryer) cloudjoin.GlobalExposureTargetLoader {
	if database == nil {
		return nil
	}
	return &awscloud.RelationshipTargetStore{DB: database}
}

// cloudflareWAFFor wires the #12305 active cloudflare_waf_ruleset loader over
// Postgres.
func cloudflareWAFFor(database db.Queryer) cloudjoin.CloudflareWAFLoader {
	if database == nil {
		return nil
	}
	return &awscloud.RelationshipTargetStore{DB: database}
}

// ecsBindingTfstateLookupFor wires the #12221 bounded active
// terraform_state_resource store for aws_ecs_service bindings.
func ecsBindingTfstateLookupFor(database db.Queryer) cloudjoin.ECSTfstateLookup {
	if database == nil {
		return nil
	}
	store := awscloud.NewECSTfstateStore(database, 0)
	if execQueryer, ok := database.(db.ExecQueryer); ok {
		store.BackendResolver = tfstatebackend.NewResolver(postgres.TerraformDriftOverlay{
			Store:  postgres.NewFactStore(execQueryer),
			Caller: postgres.TerraformBackendCallerReducer,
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

// workloadInstanceExistenceFor wires the #6785 USES readiness gate's
// graph-backed WorkloadInstance existence lookup.
func workloadInstanceExistenceFor(graphReader querycontract.GraphQuery) workloadinstance.ExistenceLookup {
	return workloadinstance.GraphExistenceLookup{Graph: graphReader}
}

func provenanceWorkloadsFor(graphReader querycontract.GraphQuery) workloadinstance.ProvenanceWorkloadLookup {
	if graphReader == nil {
		return nil
	}
	return workloadinstance.GraphProvenanceWorkloadLookup{Graph: graphReader}
}

func provenanceInstanceWriterFor(
	cypherExec workloadinstance.CypherExecutor,
	graphReader querycontract.GraphQuery,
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
