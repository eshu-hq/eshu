// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphadapter

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	codecall "github.com/eshu-hq/eshu/go/internal/reducer/code/call"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/inheritance"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	pkgcorrelation "github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/manifest"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	codeevidencewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	incidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	provenancewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/provenance"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	cyphercypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"

	// Evidence sources whose owning reducer handler or bundled rule pack keeps
	// its constant outside this package (bundled codeowners_ownership and
	// runtime_declaration_projection packs, submodule_pin_materialization.go,
	// deployable_unit_correlation_edges.go, code_import_repo_edge.go). The
	// retract must name the exact string the writer stamped, or it silently
	// retracts nothing.
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
)

const (
	retirementCodeownersEvidenceSource         = "reducer/codeowners"
	retirementRuntimeDeclarationEvidenceSource = "reducer/runtime_declaration"
	retirementSubmoduleEvidenceSource          = "reducer/submodule"
	retirementDeployableEvidenceSource         = "reducer/deployable-unit-correlation"
	retirementCodeImportEvidenceSource         = "projection/code-imports"
)

// SharedProjectionEvidenceSource resolves the evidence source the
// shared projection worker stamps (its RunnerConfig default), so the
// retirement retracts name the same source the worker's writes carry
// even if a deployment ever configures a different one.
func SharedProjectionEvidenceSource(cfg worker.RunnerConfig) string {
	if cfg.EvidenceSource != "" {
		return cfg.EvidenceSource
	}
	return worker.DefaultEvidenceSource
}

// TaintLedger is the one ledger read the taint retract needs: the
// projected-node UIDs to retract for the tombstone scopes. The
// production store is taintstore.CodeTaintEvidenceProjectedNodeStore.
type TaintLedger interface {
	ListNodeUIDsForScopes(ctx context.Context, evidenceSource string, scopeIDs []string) ([]string, error)
}

// Deps carries every graph writer the S3 graph_retract and census
// stages reach through the runner.GraphPort seam.
type Deps struct {
	EdgeWriter      *edgewriter.EdgeWriter
	Executor        sourcecypher.Executor
	Reader          readport.GraphQuery
	SemanticWriter  semantic.EntityWriter
	TaintWriter     *codeevidencewriter.CodeTaintEvidenceWriter
	TaintLedger     TaintLedger
	GenericNode     *generic.GenericNodeWriter
	GenericEdge     *generic.GenericEdgeWriter
	IncidentRouting *incidentwriter.IncidentRoutingEvidenceWriter
	Provenance      *provenancewriter.ProvenanceEdgeWriter
	Platform        *cloud.InfrastructurePlatformMaterializer
	SharedEvidence  string
}

// Adapter implements runner.GraphPort over the production graph
// writers. Every error passes through WrapRetryableNeo4jError so the
// stages' retryable classification sees transient graph failures and
// parks graph_unavailable (unless the parent lease context is done).
type Adapter struct {
	deps Deps
}

// New constructs a runner.GraphPort backed by deps.
func New(deps Deps) Adapter {
	return Adapter{deps: deps}
}

func retirementRepoRow(repoID string) model.Row {
	return model.Row{RepositoryID: repoID, Payload: map[string]any{"repo_id": repoID}}
}

// retirementRefreshRow is the whole-scope refresh row the narrowed
// retract domains (inheritance, rationale, sql_relationships,
// shell_exec) require before RetractEdges binds a repository id
// (retract_scope.go collectWholeScopeRefreshRepoIDs): without the
// refresh intent_type the whole-repository DELETE is skipped by design.
func retirementRefreshRow(repoID string) model.Row {
	return model.Row{RepositoryID: repoID, Payload: map[string]any{
		"repo_id": repoID, "intent_type": model.RepoRefreshIntentType,
	}}
}

// retirementDomainRetract resolves one plan domain to the evidence
// sources its writer stamps and the retract rows its EdgeWriter branch
// binds. Shared-worker domains carry the worker evidence source
// (sharedProjectionDomainEvidenceSource: inheritance and rationale
// special-cased, everything else the worker default); dedicated
// handler domains carry their handler source (and shared fallback where
// shared projection rows can also carry the domain).
func (a Adapter) retirementDomainRetract(domain, repoID string, scopeIDs []string) ([]string, []model.Row, error) {
	shared := a.deps.SharedEvidence
	switch domain {
	case reducercontract.DomainRepoDependency:
		// All repo-dependency projection lanes: cross-repo resolver,
		// code-import consumer edges, package-consumption edges,
		// manifest-dependency edges, plus the shared-worker default
		// fallback (repo_dependency_projection_replay.go).
		return []string{
				repo.CrossRepoEvidenceSource,
				retirementCodeImportEvidenceSource,
				pkgcorrelation.PackageConsumptionEvidenceSource,
				manifest.EvidenceSource,
				shared,
			},
			[]model.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainCodeCalls:
		return []string{codecall.EvidenceSource, codecall.RepoRefreshEvidenceSource, codecall.PythonMetaclassEvidenceSource},
			[]model.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainDocumentationEdges:
		rows := make([]model.Row, 0, len(scopeIDs))
		for _, scopeID := range scopeIDs {
			rows = append(rows, model.Row{RepositoryID: repoID, ScopeID: scopeID})
		}
		// Production DocumentationEdgeMaterializationHandler writes
		// DOCUMENTS and DOCUMENTS_REPO under reducer/documentation;
		// keep shared alongside for any shared-worker rows.
		return []string{dependency.DocumentationEvidenceSource(), shared}, rows, nil
	case reducercontract.DomainInheritanceEdges:
		return []string{inheritance.EvidenceSource}, []model.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainRationaleEdges:
		// The writer widens this source to the legacy
		// finalization/workloads stamps itself
		// (rationaleRetractEvidenceSources).
		return []string{reducercontract.RationaleEvidenceSource}, []model.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainSQLRelationships, reducercontract.DomainShellExec:
		return []string{shared}, []model.Row{retirementRefreshRow(repoID)}, nil
	case reducercontract.DomainDeployableUnitEdges:
		return []string{retirementDeployableEvidenceSource}, []model.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainCodeownersOwnershipEdges:
		return []string{retirementCodeownersEvidenceSource, shared}, []model.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainSubmodulePinEdges:
		return []string{retirementSubmoduleEvidenceSource, shared}, []model.Row{retirementRepoRow(repoID)}, nil
	case reducercontract.DomainWorkloadDependency, reducercontract.DomainHandlesRoute,
		reducercontract.DomainRunsIn, reducercontract.DomainInvokesCloudAction:
		return []string{shared}, []model.Row{retirementRepoRow(repoID)}, nil
	default:
		return nil, nil, fmt.Errorf("repository retirement graph retract: no EdgeWriter retract wired for domain %q", domain)
	}
}

// RetractDomain retracts one shared-projection edge domain for repoID.
func (a Adapter) RetractDomain(ctx context.Context, domain, repoID string, scopeIDs []string) error {
	if a.deps.EdgeWriter == nil {
		return fmt.Errorf("repository retirement graph retract: edge writer is not wired")
	}
	sources, rows, err := a.retirementDomainRetract(domain, repoID, scopeIDs)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := a.deps.EdgeWriter.RetractEdges(ctx, domain, rows, source); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(
				fmt.Errorf("retract %s edges for retired repo %s under %s: %w", domain, repoID, source, err))
		}
	}
	return nil
}

// RetractDedicated retracts one dedicated-writer step (Step* name).
func (a Adapter) RetractDedicated(ctx context.Context, step, repoID string, scopeIDs []string) error {
	var err error
	switch step {
	case retirementrunner.StepSemanticEntity:
		if a.deps.SemanticWriter == nil {
			return fmt.Errorf("repository retirement graph retract: semantic entity writer is not wired")
		}
		// Rows nil + RepoIDs set is the writer's retract-all shape:
		// semanticRetractStatements runs before zero upserts.
		_, err = a.deps.SemanticWriter.WriteSemanticEntities(ctx, semantic.EntityWrite{RepoIDs: []string{repoID}})
	case retirementrunner.StepCodeTaintEvidence:
		if a.deps.TaintWriter == nil || a.deps.TaintLedger == nil {
			return fmt.Errorf("repository retirement graph retract: code taint evidence writer or ledger is not wired")
		}
		var uids []string
		uids, err = a.deps.TaintLedger.ListNodeUIDsForScopes(ctx, taint.EvidenceSource(), scopeIDs)
		if err == nil {
			// The Postgres ledger rows stay until the S4 finalize
			// prunes them after a clean census; pruning here would
			// strand graph nodes a resumed step could no longer name.
			err = a.deps.TaintWriter.RetractCodeTaintEvidenceByUIDs(ctx, uids, scopeIDs, taint.EvidenceSource())
		}
	case retirementrunner.StepRuntimeDeclaration:
		if a.deps.GenericEdge == nil || a.deps.GenericNode == nil {
			return fmt.Errorf("repository retirement graph retract: generic graph writers are not wired")
		}
		err = a.deps.GenericEdge.RetractEdgesByRepoIDs(ctx, generic.EdgeRepoRetractSpec{
			SourceLabel:              "Repository",
			SourceIdentityKey:        "id",
			TargetLabel:              "RuntimeDeclaration",
			EdgeTypes:                []string{"DECLARES_RUNTIME"},
			EvidenceSource:           retirementRuntimeDeclarationEvidenceSource,
			RulePack:                 "runtime_declaration_projection",
			AdoptLegacyUnpackedOwner: true,
		}, []string{repoID})
		if err == nil {
			err = a.deps.GenericNode.RetractNodesByRepoIDs(ctx, generic.NodeRepoRetractSpec{
				Label:                    "RuntimeDeclaration",
				RepoProperty:             "repo_id",
				EvidenceSource:           retirementRuntimeDeclarationEvidenceSource,
				RulePack:                 "runtime_declaration_projection",
				AdoptLegacyUnpackedOwner: true,
			}, []string{repoID})
		}
	case retirementrunner.StepIncidentRouting:
		if a.deps.IncidentRouting == nil {
			return fmt.Errorf("repository retirement graph retract: incident routing writer is not wired")
		}
		err = a.deps.IncidentRouting.RetractIncidentRoutingEvidence(ctx, scopeIDs, "", incident.EvidenceSource())
	case retirementrunner.StepProvenanceBuiltFrom:
		if a.deps.Provenance == nil {
			return fmt.Errorf("repository retirement graph retract: provenance edge writer is not wired")
		}
		for _, scopeID := range scopeIDs {
			for _, source := range []string{run.CICDWorkflowImageBuiltFromEvidenceSource, identity.ContainerImageBuiltFromProvenanceEvidenceSource} {
				if err = a.deps.Provenance.RetractBuiltFromEdges(ctx, scopeID, "", source); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
	case retirementrunner.StepPlatformInfra:
		if a.deps.Platform == nil {
			return fmt.Errorf("repository retirement graph retract: platform materializer is not wired")
		}
		err = a.deps.Platform.RetractStale(ctx, []string{repoID})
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
			Operation: string(stmt.Operation),
		})
	}
	return out
}

// StatementsFor builds the Cypher statements for one node-retract or
// Repository-demotion step.
func (a Adapter) StatementsFor(step string, in retirementrunner.GraphStepInputs) ([]retirementrunner.GraphStatement, error) {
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
		return many(cyphercypherretirement.BuildRetirementCanonicalNodeRetractStatements(in.RepoID, in.RetirementID))
	case retirementrunner.StepG5File:
		return one(cyphercypherretirement.BuildRetirementFileRetractStatement(in.RepoID))
	case retirementrunner.StepG5Workload:
		return many(cyphercypherretirement.BuildRetirementWorkloadRetractStatements(in.RepoID))
	case retirementrunner.StepG5ScopeNodes:
		return many(cyphercypherretirement.BuildRetirementScopeNodeRetractStatements(in.ScopeIDs))
	case retirementrunner.StepG5RepoOutgoingEdges:
		return many(cyphercypherretirement.BuildRetirementRepositoryOutgoingEdgeRetractStatements(in.RepoID))
	case retirementrunner.StepG5Parameter:
		return one(cyphercypherretirement.BuildRetirementParameterRetractStatement(in.RepoRoot, in.NestedRoots))
	case retirementrunner.StepG6Demote:
		return one(cyphercypherretirement.BuildRetirementRepositoryDemoteStatement(in.RepoID, in.RetirementID))
	default:
		return nil, fmt.Errorf("repository retirement graph retract: no statements wired for step %q", step)
	}
}

// Execute runs one built Cypher statement through the configured graph
// executor.
func (a Adapter) Execute(ctx context.Context, stmt retirementrunner.GraphStatement) error {
	if a.deps.Executor == nil {
		return fmt.Errorf("repository retirement graph retract: graph executor is not wired")
	}
	err := a.deps.Executor.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.Operation(stmt.Operation),
		Cypher:     stmt.Cypher,
		Parameters: stmt.Parameters,
	})
	if err != nil {
		return sourcecypher.WrapRetryableNeo4jError(
			fmt.Errorf("execute retirement graph statement %s: %w", stmt.Name, err))
	}
	return nil
}

// RootReads answers the G5p shared-root and nested-roots queries for
// repoID and root.
func (a Adapter) RootReads(ctx context.Context, repoID, root string) ([]string, []string, error) {
	if a.deps.Reader == nil {
		return nil, nil, fmt.Errorf("repository retirement graph retract: graph reader is not wired")
	}
	sharedQuery, sharedParams := cyphercypherretirement.RetirementSharedRootQuery(repoID, root)
	sharedRows, err := a.deps.Reader.Run(ctx, sharedQuery, sharedParams)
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
	nestedQuery, nestedParams, err := cyphercypherretirement.RetirementNestedRootsQuery(repoID, root)
	if err != nil {
		return nil, nil, err
	}
	nestedRows, err := a.deps.Reader.Run(ctx, nestedQuery, nestedParams)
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

// CensusArms builds the anchored 2z residue-census arms for in.
func (a Adapter) CensusArms(in retirementrunner.GraphStepInputs, includeParameters bool) ([]retirementrunner.GraphStatement, error) {
	checks, err := cyphercypherretirement.BuildRetirementResidueCensus(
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

// QueryCount runs one census arm and parses its integer count.
func (a Adapter) QueryCount(ctx context.Context, stmt retirementrunner.GraphStatement) (int64, error) {
	if a.deps.Reader == nil {
		return 0, fmt.Errorf("repository retirement census: graph reader is not wired")
	}
	rows, err := a.deps.Reader.Run(ctx, stmt.Cypher, stmt.Parameters)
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

var _ retirementrunner.GraphPort = Adapter{}
