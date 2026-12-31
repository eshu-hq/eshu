// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	crossrepocontract "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	evidencecontract "github.com/eshu-hq/eshu/go/internal/contract/evidence"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// RetractionKindOrphanedSupersededCrossRepo is the bounded kind label recorded
// on eshu_dp_relationship_generation_retractions_total when maintenance emits
// a retract:repo:<repo_id> intent and successfully activates the target active
// repository generation that has no deployment_mapping work item while
// shared_projection_acceptance previously pointed at a superseded generation.
const RetractionKindOrphanedSupersededCrossRepo = "orphaned_superseded_cross_repo_retracted"

const listOrphanedSupersededCrossRepoSQL = `
SELECT DISTINCT s.scope_id, acc.acceptance_unit_id, s.active_generation_id, acc.generation_id
FROM ingestion_scopes AS s
JOIN scope_generations AS sg
  ON sg.scope_id = s.scope_id
 AND sg.generation_id = s.active_generation_id
 AND sg.status = 'active'
JOIN shared_projection_acceptance AS acc
  ON acc.scope_id = s.scope_id
 AND acc.source_run_id = 'repo_dependency:' || s.scope_id
WHERE s.scope_kind = 'repository'
  AND s.scope_id = ANY($1::text[])
  AND NOT EXISTS (
    SELECT 1
    FROM relationship_generations AS rg
    WHERE rg.generation_id = s.active_generation_id
      AND rg.scope = s.scope_id
      AND rg.status = 'active'
  )
  AND EXISTS (
    SELECT 1
    FROM fact_work_items AS p
    WHERE p.scope_id = s.scope_id
      AND p.generation_id = s.active_generation_id
      AND p.stage = 'projector'
      AND p.domain = 'source_local'
      AND p.status = 'succeeded'
  )
  AND NOT EXISTS (
    SELECT 1
    FROM fact_work_items AS dm
    WHERE dm.scope_id = s.scope_id
      AND dm.generation_id = s.active_generation_id
      AND dm.stage = 'reducer'
      AND dm.domain = $2
  )
  AND (
    (
      acc.generation_id <> s.active_generation_id
      AND NOT EXISTS (
        SELECT 1
        FROM shared_projection_intents AS cur
        WHERE cur.scope_id = s.scope_id
          AND cur.generation_id = s.active_generation_id
          AND cur.projection_domain = 'repo_dependency'
          AND cur.source_run_id = 'repo_dependency:' || s.scope_id
      )
    )
    OR (
      acc.generation_id = s.active_generation_id
      AND EXISTS (
        SELECT 1
        FROM shared_projection_intents AS cur
        WHERE cur.scope_id = s.scope_id
          AND cur.generation_id = s.active_generation_id
          AND cur.projection_domain = 'repo_dependency'
          AND cur.source_run_id = 'repo_dependency:' || s.scope_id
          AND cur.partition_key = 'retract:repo:' || acc.acceptance_unit_id
          AND cur.completed_at IS NULL
      )
    )
  )
ORDER BY s.scope_id, acc.acceptance_unit_id
`

type orphanedSupersededCrossRepoTarget struct {
	scopeID              string
	acceptanceUnitID     string
	activeGenerationID   string
	acceptedGenerationID string
}

// RetractOrphanedSupersededCrossRepoDependencies checks the bounded scopeIDs
// window for active repository generations whose source_local projection
// succeeded with no deployment_mapping work item while
// shared_projection_acceptance for repo_dependency:<scope_id> still points at a
// superseded generation (or already wrote an unactivated pending
// retract:repo:<repo_id> intent under the active generation). For each such
// scope it writes one idempotent retract:repo:<repo_id> intent under the active
// generation and advances shared_projection_acceptance via
// ReplaceRepoDependencyGenerationIntents when acceptance has not yet advanced,
// then fences activation in relationship_generations through
// RelationshipStore.ActivateOrphanedRetractionGeneration so GateOnActive admits
// RepoDependencyProjectionRunner without risking superseding a newer active
// generation. Wake-phase ActivationWakeContentionError (55P03/40P01) logs a
// warning and continues so a wake-contended scope does not abort the remaining
// batch or downstream reopen waves (the pre-activation per-scope rendezvous
// advisory lock inherits activateWithConsumerWake's shared wait semantics,
// bounded by ctx). RetractionKindOrphanedSupersededCrossRepo is incremented
// only when a retraction intent was emitted and fenced activation succeeded;
// fence rejections emit deferred_backfill_orphaned_cross_repo_activation_fenced.
// Returns 0 without opening a write transaction at steady state.
func RetractOrphanedSupersededCrossRepoDependencies(
	ctx context.Context,
	database db.ExecQueryer,
	scopeIDs []string,
	instruments *telemetry.Instruments,
	now time.Time,
) (int64, error) {
	if database == nil || len(scopeIDs) == 0 {
		return 0, nil
	}
	rows, err := database.QueryContext(
		ctx,
		listOrphanedSupersededCrossRepoSQL,
		array.StringArray(scopeIDs),
		string(reducercontract.DomainDeploymentMapping),
	)
	if err != nil {
		return 0, fmt.Errorf("list orphaned superseded cross-repo dependencies: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var targets []orphanedSupersededCrossRepoTarget
	for rows.Next() {
		var t orphanedSupersededCrossRepoTarget
		if err := rows.Scan(&t.scopeID, &t.acceptanceUnitID, &t.activeGenerationID, &t.acceptedGenerationID); err != nil {
			return 0, fmt.Errorf("scan orphaned superseded cross-repo target: %w", err)
		}
		if strings.TrimSpace(t.scopeID) == "" ||
			strings.TrimSpace(t.acceptanceUnitID) == "" ||
			strings.TrimSpace(t.activeGenerationID) == "" ||
			strings.TrimSpace(t.acceptedGenerationID) == "" {
			continue
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate orphaned superseded cross-repo targets: %w", err)
	}
	if len(targets) == 0 {
		return 0, nil
	}

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	writer := intents.NewSharedIntentAcceptanceWriterWithInstruments(database, instruments)
	relStore := NewRelationshipStore(database).WithInstruments(instruments)
	var transitioned int64
	for _, target := range targets {
		emittedRetract := target.acceptedGenerationID != target.activeGenerationID
		if emittedRetract {
			sourceRunID := "repo_dependency:" + target.scopeID
			retractRow := sharedintent.Build(sharedintent.Input{
				ProjectionDomain: reducercontract.DomainRepoDependency,
				PartitionKey:     fmt.Sprintf("retract:repo:%s", target.acceptanceUnitID),
				ScopeID:          target.scopeID,
				AcceptanceUnitID: target.acceptanceUnitID,
				RepositoryID:     target.acceptanceUnitID,
				SourceRunID:      sourceRunID,
				GenerationID:     target.activeGenerationID,
				Payload: map[string]any{
					"repo_id":         target.acceptanceUnitID,
					"action":          "retract",
					"evidence_source": evidencecontract.CrossRepoEvidenceSource,
					"generation_id":   target.activeGenerationID,
				},
				CreatedAt: now,
			})
			if _, err := writer.ReplaceRepoDependencyGenerationIntents(ctx, crossrepocontract.RepoDependencyGenerationReplace[sharedintent.Row]{
				ScopeID:      target.scopeID,
				GenerationID: target.activeGenerationID,
				SourceRunID:  sourceRunID,
				RetractRows:  []sharedintent.Row{retractRow},
			}); err != nil {
				return transitioned, fmt.Errorf("retract orphaned superseded cross-repo edges for scope %q: %w", target.scopeID, err)
			}
		}
		activated, err := relStore.ActivateOrphanedRetractionGeneration(ctx, target.activeGenerationID, target.scopeID)
		if err != nil {
			var contention ActivationWakeContentionError
			if errors.As(err, &contention) {
				slog.Default().WarnContext(
					ctx,
					"deferred_backfill_orphaned_cross_repo_activation_contended",
					slog.String("scope_id", target.scopeID),
					slog.String("repo_id", target.acceptanceUnitID),
					slog.String("generation_id", target.activeGenerationID),
					slog.String("error", err.Error()),
				)
				continue
			}
			return transitioned, fmt.Errorf("activate orphaned cross-repo retraction generation for scope %q: %w", target.scopeID, err)
		}
		if !activated {
			slog.Default().InfoContext(
				ctx,
				"deferred_backfill_orphaned_cross_repo_activation_fenced",
				slog.String("scope_id", target.scopeID),
				slog.String("repo_id", target.acceptanceUnitID),
				slog.String("generation_id", target.activeGenerationID),
				slog.Bool("emitted_retract", emittedRetract),
			)
			continue
		}
		transitioned++
		if emittedRetract {
			if instruments != nil && instruments.RelationshipGenerationRetractions != nil {
				instruments.RelationshipGenerationRetractions.Add(
					ctx, 1, metric.WithAttributes(telemetry.AttrKind(RetractionKindOrphanedSupersededCrossRepo)),
				)
			}
			log.Printf(
				"deferred_backfill_orphaned_cross_repo_retracted scope_id=%q repo_id=%q generation_id=%q",
				target.scopeID, target.acceptanceUnitID, target.activeGenerationID,
			)
		} else {
			log.Printf(
				"deferred_backfill_orphaned_cross_repo_activated scope_id=%q repo_id=%q generation_id=%q",
				target.scopeID, target.acceptanceUnitID, target.activeGenerationID,
			)
		}
	}
	return transitioned, nil
}

// UpsertEvidenceFacts persists evidence facts for a generation in bounded
// multi-row INSERT batches.
func (s *RelationshipStore) UpsertEvidenceFacts(
	ctx context.Context,
	generationID string,
	facts []relationships.EvidenceFact,
) error {
	return pgshared.UpsertEvidenceFacts(ctx, s.database, generationID, facts)
}

// UpsertEvidenceFactsCounted persists evidence facts for a generation and
// returns the number of newly inserted rows.
func (s *RelationshipStore) UpsertEvidenceFactsCounted(
	ctx context.Context,
	generationID string,
	facts []relationships.EvidenceFact,
) (int64, error) {
	return pgshared.UpsertEvidenceFactsCounted(ctx, s.database, generationID, facts)
}

// RetractTerraformRemoteStateEvidence deletes the TERRAFORM_REMOTE_STATE
// READS_CONFIG_FROM rows sourced at sourceRepoID under generationID whose
// evidence_id is not one of keep's.
func (s *RelationshipStore) RetractTerraformRemoteStateEvidence(
	ctx context.Context,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	return pgshared.RetractTerraformRemoteStateEvidence(ctx, s.database, generationID, sourceRepoID, keep)
}

// RetractTerraformModuleSourceEvidence deletes the TERRAFORM_MODULE_SOURCE
// USES_MODULE rows sourced at sourceRepoID under generationID whose
// evidence_id is not one of keep's (#13678).
func (s *RelationshipStore) RetractTerraformModuleSourceEvidence(
	ctx context.Context,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	return pgshared.RetractTerraformModuleSourceEvidence(ctx, s.database, generationID, sourceRepoID, keep)
}
