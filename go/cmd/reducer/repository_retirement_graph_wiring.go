// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	codecall "github.com/eshu-hq/eshu/go/internal/reducer/code/call"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/inheritance"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/reducer/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	taintstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Evidence sources whose owning reducer handler keeps its constant
// unexported (code/owners/handler.go, submodule_pin_materialization.go,
// deployable_unit_correlation_edges.go, code_import_repo_edge.go). The
// retract must name the exact string the handler's WriteEdges stamped,
// or it silently retracts nothing; the handlers call EdgeWriter
// directly precisely so these sources stay theirs.
const (
	retirementCodeownersEvidenceSource = "reducer/codeowners"
	retirementSubmoduleEvidenceSource  = "reducer/submodule"
	retirementDeployableEvidenceSource = "reducer/deployable-unit-correlation"
	retirementCodeImportEvidenceSource = "projection/code-imports"
)

// sharedProjectionEvidenceSource resolves the evidence source the
// shared projection worker stamps (its RunnerConfig default), so the
// retirement retracts name the same source the worker's writes carry
// even if a deployment ever configures a different one.
func sharedProjectionEvidenceSource(cfg worker.RunnerConfig) string {
	if cfg.EvidenceSource != "" {
		return cfg.EvidenceSource
	}
	return worker.DefaultEvidenceSource
}

// repositoryRetirementGraphDeps carries every graph writer the S3
// graph_retract/census stages reach through the runner.GraphPort seam.
// The runner package cannot import these writers itself (a cycle
// through internal/reducer), so main constructs them here.
type repositoryRetirementGraphDeps struct {
	edgeWriter         *edgewriter.EdgeWriter
	executor           sourcecypher.Executor
	reader             querycontract.GraphQuery
	semanticWriter     semantic.EntityWriter
	taintWriter        *edgewriter.CodeTaintEvidenceWriter
	taintLedger        retirementTaintLedger
	runtimeDeclaration *edgewriter.RuntimeDeclarationWriter
	incidentRouting    *edgewriter.IncidentRoutingEvidenceWriter
	provenance         *edgewriter.ProvenanceEdgeWriter
	platform           *reducer.InfrastructurePlatformMaterializer
	sharedEvidence     string
}

// retirementTaintLedger is the one ledger read the taint retract
// needs: the projected-node UIDs to retract for the tombstone scopes.
// The production store is taintstore.CodeTaintEvidenceProjectedNodeStore.
type retirementTaintLedger interface {
	ListNodeUIDsForScopes(ctx context.Context, evidenceSource string, scopeIDs []string) ([]string, error)
}

// retirementGraphAdapter implements runner.GraphPort over the
// production graph writers. Every error passes through
// WrapRetryableNeo4jError so the stages' retryable classification sees
// transient graph failures and parks graph_unavailable.
type retirementGraphAdapter struct {
	deps repositoryRetirementGraphDeps
}

func retirementRepoRow(repoID string) sharedintent.Row {
	return sharedintent.Row{RepositoryID: repoID, Payload: map[string]any{"repo_id": repoID}}
}

// retirementRefreshRow is the whole-scope refresh row the narrowed
// retract domains (inheritance, rationale, sql_relationships,
// shell_exec) require before RetractEdges binds a repository id
// (retract_scope.go collectWholeScopeRefreshRepoIDs): without the
// refresh intent_type the whole-repository DELETE is skipped by design.
func retirementRefreshRow(repoID string) sharedintent.Row {
	return sharedintent.Row{RepositoryID: repoID, Payload: map[string]any{
		"repo_id": repoID, "intent_type": sharedintent.RepoRefreshIntentType,
	}}
}

// retirementDomainRetract resolves one plan domain to the evidence
// sources its writer stamps and the retract rows its EdgeWriter branch
// binds. Shared-worker domains carry the worker evidence source
// (sharedProjectionDomainEvidenceSource: inheritance and rationale
// special-cased, everything else the worker default); the dedicated
// handler domains carry their handler source.
func (a retirementGraphAdapter) retirementDomainRetract(domain, repoID string, scopeIDs []string) ([]string, []sharedintent.Row, error) {
	shared := a.deps.sharedEvidence
	switch domain {
	case reducercontract.DomainRepoDependency:
		// Both lanes of the repo-dependency projection: the cross-repo
		// resolver and the code-import consumer edges
		// (DomainCodeImportRepoEdge rides this step).
		return []string{crossrepo.CrossRepoEvidenceSource, retirementCodeImportEvidenceSource},
			[]sharedintent.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainCodeCalls:
		return []string{codecall.EvidenceSource, codecall.RepoRefreshEvidenceSource, codecall.PythonMetaclassEvidenceSource},
			[]sharedintent.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainDocumentationEdges:
		rows := make([]sharedintent.Row, 0, len(scopeIDs))
		for _, scopeID := range scopeIDs {
			rows = append(rows, sharedintent.Row{RepositoryID: repoID, ScopeID: scopeID})
		}
		return []string{shared}, rows, nil
	case reducercontract.DomainInheritanceEdges:
		return []string{inheritance.EvidenceSource}, []sharedintent.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainRationaleEdges:
		// The writer widens this source to the legacy
		// finalization/workloads stamps itself
		// (rationaleRetractEvidenceSources).
		return []string{reducercontract.RationaleEvidenceSource}, []sharedintent.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainSQLRelationships, reducercontract.DomainShellExec:
		return []string{shared}, []sharedintent.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainDeployableUnitEdges:
		return []string{retirementDeployableEvidenceSource}, []sharedintent.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainCodeownersOwnershipEdges:
		return []string{retirementCodeownersEvidenceSource}, []sharedintent.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainSubmodulePinEdges:
		return []string{retirementSubmoduleEvidenceSource}, []sharedintent.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainWorkloadDependency, reducercontract.DomainHandlesRoute,
		reducercontract.DomainRunsIn, reducercontract.DomainInvokesCloudAction:
		return []string{shared}, []sharedintent.Row{retirementRepoRow(repoID)}, nil
	default:
		return nil, nil, fmt.Errorf("repository retirement graph retract: no EdgeWriter retract wired for domain %q", domain)
	}
}

func (a retirementGraphAdapter) RetractDomain(ctx context.Context, domain, repoID string, scopeIDs []string) error {
	if a.deps.edgeWriter == nil {
		return fmt.Errorf("repository retirement graph retract: edge writer is not wired")
	}
	sources, rows, err := a.retirementDomainRetract(domain, repoID, scopeIDs)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := a.deps.edgeWriter.RetractEdges(ctx, domain, rows, source); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(
				fmt.Errorf("retract %s edges for retired repo %s under %s: %w", domain, repoID, source, err))
		}
	}
	return nil
}

func (a retirementGraphAdapter) RetractDedicated(ctx context.Context, step, repoID string, scopeIDs []string) error {
	var err error
	switch step {
	case retirementrunner.StepSemanticEntity:
		if a.deps.semanticWriter == nil {
			return fmt.Errorf("repository retirement graph retract: semantic entity writer is not wired")
		}
		// Rows nil + RepoIDs set is the writer's retract-all shape:
		// semanticRetractStatements runs before zero upserts.
		_, err = a.deps.semanticWriter.WriteSemanticEntities(ctx, semantic.EntityWrite{RepoIDs: []string{repoID}})
	case retirementrunner.StepCodeTaintEvidence:
		if a.deps.taintWriter == nil || a.deps.taintLedger == nil {
			return fmt.Errorf("repository retirement graph retract: code taint evidence writer or ledger is not wired")
		}
		var uids []string
		uids, err = a.deps.taintLedger.ListNodeUIDsForScopes(ctx, taint.EvidenceSource(), scopeIDs)
		if err == nil {
			// The Postgres ledger rows stay until the S4 finalize
			// prunes them after a clean census; pruning here would
			// strand graph nodes a resumed step could no longer name.
			err = a.deps.taintWriter.RetractCodeTaintEvidenceByUIDs(ctx, uids, scopeIDs, taint.EvidenceSource())
		}
	case retirementrunner.StepRuntimeDeclaration:
		if a.deps.runtimeDeclaration == nil {
			return fmt.Errorf("repository retirement graph retract: runtime declaration writer is not wired")
		}
		err = a.deps.runtimeDeclaration.RetractRuntimeDeclarations(ctx, []string{repoID}, declaration.EvidenceSource)
	case retirementrunner.StepIncidentRouting:
		if a.deps.incidentRouting == nil {
			return fmt.Errorf("repository retirement graph retract: incident routing writer is not wired")
		}
		err = a.deps.incidentRouting.RetractIncidentRoutingEvidence(ctx, scopeIDs, "", incident.EvidenceSource())
	case retirementrunner.StepProvenanceBuiltFrom:
		if a.deps.provenance == nil {
			return fmt.Errorf("repository retirement graph retract: provenance edge writer is not wired")
		}
		for _, scopeID := range scopeIDs {
			for _, source := range []string{cicdrun.CICDWorkflowImageBuiltFromEvidenceSource, containerimage.ContainerImageBuiltFromProvenanceEvidenceSource} {
				if err = a.deps.provenance.RetractBuiltFromEdges(ctx, scopeID, "", source); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
	case retirementrunner.StepPlatformInfra:
		if a.deps.platform == nil {
			return fmt.Errorf("repository retirement graph retract: platform materializer is not wired")
		}
		err = a.deps.platform.RetractStale(ctx, []string{repoID})
	default:
		return fmt.Errorf("repository retirement graph retract: no dedicated retract wired for step %q", step)
	}
	if err != nil {
		return sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("retirement dedicated retract %s for repo %s: %w", step, repoID, err))
	}
	return nil
}

func retirementGraphStatements(step string, stmts []sourcecypher.Statement) []retirementrunner.GraphStatement {
	out := make([]retirementrunner.GraphStatement, 0, len(stmts))
	for _, stmt := range stmts {
		out = append(out, retirementrunner.GraphStatement{
			Name: step, Cypher: stmt.Cypher, Parameters: stmt.Parameters,
			Operation: string(stmt.Operation), Drain: stmt.Drain, DrainVar: stmt.DrainVar,
		})
	}
	return out
}

func (a retirementGraphAdapter) StatementsFor(step string, in retirementrunner.GraphStepInputs) ([]retirementrunner.GraphStatement, error) {
	one := func(stmt sourcecypher.Statement, err error) ([]retirementrunner.GraphStatement, error) {
		if err != nil {
			return nil, err
		}
		return retirementGraphStatements(step, []sourcecypher.Statement{stmt}), nil
	}
	many := func(stmts []sourcecypher.Statement, err error) ([]retirementrunner.GraphStatement, error) {
		if err != nil {
			return nil, err
		}
		return retirementGraphStatements(step, stmts), nil
	}
	switch step {
	case retirementrunner.StepG5Canonical:
		return many(sourcecypher.BuildRetirementCanonicalNodeRetractStatements(in.RepoID, in.RetirementID))
	case retirementrunner.StepG5File:
		return one(sourcecypher.BuildRetirementFileRetractStatement(in.RepoID))
	case retirementrunner.StepG5Workload:
		return many(sourcecypher.BuildRetirementWorkloadRetractStatements(in.RepoID))
	case retirementrunner.StepG5ScopeNodes:
		return many(sourcecypher.BuildRetirementScopeNodeRetractStatements(in.ScopeIDs))
	case retirementrunner.StepG5Parameter:
		return one(sourcecypher.BuildRetirementParameterRetractStatement(in.RepoRoot, in.NestedRoots))
	case retirementrunner.StepG6Demote:
		return one(sourcecypher.BuildRetirementRepositoryDemoteStatement(in.RepoID, in.RetirementID))
	default:
		return nil, fmt.Errorf("repository retirement graph retract: no statements wired for step %q", step)
	}
}

func (a retirementGraphAdapter) Execute(ctx context.Context, stmt retirementrunner.GraphStatement) error {
	if a.deps.executor == nil {
		return fmt.Errorf("repository retirement graph retract: graph executor is not wired")
	}
	err := a.deps.executor.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.Operation(stmt.Operation),
		Cypher:     stmt.Cypher,
		Parameters: stmt.Parameters,
		Drain:      stmt.Drain,
		DrainVar:   stmt.DrainVar,
	})
	if err != nil {
		return sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("execute retirement graph statement %s: %w", stmt.Name, err))
	}
	return nil
}

func (a retirementGraphAdapter) RootReads(ctx context.Context, repoID, root string) ([]string, []string, error) {
	if a.deps.reader == nil {
		return nil, nil, fmt.Errorf("repository retirement graph retract: graph reader is not wired")
	}
	sharedQuery, sharedParams := sourcecypher.RetirementSharedRootQuery(repoID, root)
	sharedRows, err := a.deps.reader.Run(ctx, sharedQuery, sharedParams)
	if err != nil {
		return nil, nil, sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("retirement shared-root read for %s: %w", repoID, err))
	}
	shared := make([]string, 0, len(sharedRows))
	for _, row := range sharedRows {
		if id, ok := row["repo_id"].(string); ok && id != "" {
			shared = append(shared, id)
		}
	}
	nestedQuery, nestedParams, err := sourcecypher.RetirementNestedRootsQuery(repoID, root)
	if err != nil {
		return nil, nil, err
	}
	nestedRows, err := a.deps.reader.Run(ctx, nestedQuery, nestedParams)
	if err != nil {
		return nil, nil, sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("retirement nested-roots read for %s: %w", repoID, err))
	}
	nested := make([]string, 0, len(nestedRows))
	for _, row := range nestedRows {
		if path, ok := row["path"].(string); ok && path != "" {
			nested = append(nested, path)
		}
	}
	return shared, nested, nil
}

func (a retirementGraphAdapter) CensusArms(in retirementrunner.GraphStepInputs, includeParameters bool) ([]retirementrunner.GraphStatement, error) {
	checks, err := sourcecypher.BuildRetirementResidueCensus(
		in.RepoID, in.RepoRoot, in.NestedRoots, in.ScopeIDs, includeParameters)
	if err != nil {
		return nil, err
	}
	arms := make([]retirementrunner.GraphStatement, 0, len(checks))
	for _, check := range checks {
		arms = append(arms, retirementrunner.GraphStatement{
			Name: check.Name, Cypher: check.Cypher, Parameters: check.Parameters,
		})
	}
	return arms, nil
}

func (a retirementGraphAdapter) QueryCount(ctx context.Context, stmt retirementrunner.GraphStatement) (int64, error) {
	if a.deps.reader == nil {
		return 0, fmt.Errorf("repository retirement census: graph reader is not wired")
	}
	rows, err := a.deps.reader.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return 0, sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("retirement census arm %s: %w", stmt.Name, err))
	}
	if len(rows) == 0 {
		return 0, fmt.Errorf("retirement census arm %s: no count row returned", stmt.Name)
	}
	switch count := rows[0]["count"].(type) {
	case int64:
		return count, nil
	case int:
		return int64(count), nil
	case float64:
		return int64(count), nil
	default:
		return 0, fmt.Errorf("retirement census arm %s: count has type %T, want an integer", stmt.Name, rows[0]["count"])
	}
}

var _ retirementrunner.GraphPort = retirementGraphAdapter{}

// repositoryRetirementGraphDepsFor assembles the graph writers the
// retirement graph stages drive. It builds nothing while the runner
// switch is off, so the default deployment stays free of the extra
// writer construction. The semantic writer is a fresh UNFENCED
// instance: the retirement retract writes no generation, so the
// generation-freshness fence the projection writer carries would only
// refuse a repo whose scopes are mid-purge.
func repositoryRetirementGraphDepsFor(
	getenv func(string) string,
	database db.ExecQueryer,
	edgeWriter *edgewriter.EdgeWriter,
	executor sourcecypher.Executor,
	reader querycontract.GraphQuery,
	graphWriters canonicalGraphWriters,
	cypherExec reducer.CypherExecutor,
	semanticExecutor sourcecypher.Executor,
	graphBackend runtimecfg.GraphBackend,
	sharedEvidence string,
) (repositoryRetirementGraphDeps, error) {
	enabled, err := loadRepositoryRetirementRunnerEnabled(getenv)
	if err != nil {
		return repositoryRetirementGraphDeps{}, err
	}
	if !enabled {
		return repositoryRetirementGraphDeps{}, nil
	}
	semanticWriter, err := semanticEntityWriterForGraphBackend(
		semanticExecutor, neo4jBatchSize(getenv), graphBackend, getenv, nil)
	if err != nil {
		return repositoryRetirementGraphDeps{}, fmt.Errorf("build retirement semantic entity writer: %w", err)
	}
	taintLedger := taintstore.NewCodeTaintEvidenceProjectedNodeStore(database)
	return repositoryRetirementGraphDeps{
		edgeWriter:         edgeWriter,
		executor:           executor,
		reader:             reader,
		semanticWriter:     semanticWriter,
		taintWriter:        graphWriters.codeTaintEvidence,
		taintLedger:        taintLedger,
		runtimeDeclaration: graphWriters.runtimeDeclaration,
		incidentRouting:    graphWriters.incidentRoutingEvidence,
		provenance:         graphWriters.provenanceEdge,
		platform:           reducer.NewInfrastructurePlatformMaterializer(cypherExec),
		sharedEvidence:     sharedEvidence,
	}, nil
}
