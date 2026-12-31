// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
)

// Content writer SQL constants and column counts live in
// content_writer_sql.go so this file stays focused on the ContentWriter
// behavior (struct, setters, Write, batch helpers).

// ContentWriter persists repo-local content rows into the canonical content store.
type ContentWriter struct {
	database              db.ExecQueryer
	entityBatchSize       int
	batchConcurrency      int
	Now                   func() time.Time
	Logger                *slog.Logger
	instruments           *telemetry.Instruments
	configArtifactDeriver ConfigArtifactDeriver
	configArtifactTracer  trace.Tracer
	// outcomeSampler picks the small file batches whose upsert outcome is
	// classified (#8950); nil classifies every batch.
	outcomeSampler *outcomeSampler
}

// NewContentWriter constructs a Postgres-backed canonical content writer.
// Batch concurrency is resolved once here so a long-running ingester does not
// pick up live env changes mid-run; callers that want to override pass
// WithBatchConcurrency after construction.
func NewContentWriter(database db.ExecQueryer) ContentWriter {
	return ContentWriter{
		database:         database,
		batchConcurrency: contentWriterBatchConcurrencyFromEnv(),
		outcomeSampler:   &outcomeSampler{minRows: contentFileOutcomeMinBatchRows, every: contentFileOutcomeSampleEvery},
	}
}

// WithLogger returns a copy that emits per-stage write timings to logger.
func (w ContentWriter) WithLogger(logger *slog.Logger) ContentWriter {
	w.Logger = logger
	return w
}

// WithInstruments returns a copy that records content-writer metrics, such as
// eshu_dp_infra_inventory_derives_total.
func (w ContentWriter) WithInstruments(instruments *telemetry.Instruments) ContentWriter {
	w.instruments = instruments
	return w
}

// WithEntityBatchSize returns a copy that uses size for content-entity upsert batches.
func (w ContentWriter) WithEntityBatchSize(size int) ContentWriter {
	if size > 0 {
		w.entityBatchSize = size
	}
	return w
}

// WithBatchConcurrency returns a copy that runs content-entity upsert batches
// with the given worker fan-out. Zero or negative falls back to the
// env/runtime default resolved at construction time. The package-level cap
// in contentWriterBatchConcurrencyCap applies regardless of the value passed.
func (w ContentWriter) WithBatchConcurrency(workers int) ContentWriter {
	if workers > 0 {
		if workers > contentWriterBatchConcurrencyCap {
			workers = contentWriterBatchConcurrencyCap
		}
		w.batchConcurrency = workers
	}
	return w
}

// effectiveBatchConcurrency returns the worker count to use for content-entity
// upsert fan-out, falling back to the env/runtime default if no value was set
// at construction.
func (w ContentWriter) effectiveBatchConcurrency() int {
	if w.batchConcurrency > 0 {
		return w.batchConcurrency
	}
	return contentWriterDefaultBatchConcurrency()
}

// preparedFileRow holds prepared file record values for batched insertion.
type preparedFileRow struct {
	repoID          string
	path            string
	commitSHA       any
	body            string
	installNames    []string
	contentHash     string
	lineCount       int
	language        any
	artifactType    any
	templateDialect any
	iacRelevant     any
}

// preparedEntityRow holds prepared entity record values for batched insertion.
type preparedEntityRow struct {
	entityID        string
	repoID          string
	path            string
	entityType      string
	entityName      string
	startLine       int
	endLine         int
	startByte       any
	endByte         any
	language        any
	artifactType    any
	templateDialect any
	iacRelevant     any
	sourceCache     string
	metadataJSON    []byte
	// fingerprint carries the #6835 code-divergence side-table row decoded
	// from the entity metadata keys. hasFingerprint is false when the
	// entity was not fingerprinted (absent means "not fingerprinted").
	fingerprint preparedFingerprintRow
}

// Write persists canonical file and entity rows and removes tombstoned rows.
//
// Completeness contract (load-bearing for reapStaleContentEntities in
// content/reap.go): for every touched file, callers MUST pass the
// file's COMPLETE entity set — every label, in one Write call — never a
// partial or label-filtered batch. reapStaleContentEntities assumes each
// call's fresh rows already are each touched path's full fresh identity set;
// a caller that splits one file's entities across two Write calls would
// break that assumption and make the reap over-delete the labels the
// split-out call didn't carry (the #5147/#5327 defect class). See
// reapStaleContentEntities's doc for the current callers that uphold this.
func (w ContentWriter) Write(ctx context.Context, materialization contentpkg.Materialization) (contentpkg.Result, error) {
	if w.database == nil {
		return contentpkg.Result{}, fmt.Errorf("content writer database is required")
	}

	cloned := materialization.Clone()
	if strings.TrimSpace(cloned.RepoID) == "" {
		return contentpkg.Result{}, fmt.Errorf("content materialization repo_id is required")
	}

	indexedAt := w.now()
	filePrepareStart := time.Now()
	result := contentpkg.Result{
		ScopeID:            cloned.ScopeID,
		GenerationID:       cloned.GenerationID,
		RecordCount:        len(cloned.Records),
		EntityCount:        len(cloned.Entities),
		RepositoryRefCount: len(cloned.RepositoryRefs),
	}

	if len(cloned.RepositoryRefs) > 0 {
		refPrepareStart := time.Now()
		repositoryRefRows, err := prepareRepositoryRefRows(cloned.RepoID, cloned.RepositoryRefs, indexedAt)
		if err != nil {
			return contentpkg.Result{}, err
		}
		result.RepositoryRefCount = len(repositoryRefRows)
		w.logStage(
			ctx, cloned, "prepare_repository_refs", refPrepareStart,
			"row_count", len(repositoryRefRows),
		)

		refUpsertStart := time.Now()
		if err := w.upsertRepositoryRefs(ctx, cloned.RepoID, repositoryRefRows, indexedAt); err != nil {
			return contentpkg.Result{}, err
		}
		w.logStage(
			ctx, cloned, "upsert_repository_refs", refUpsertStart,
			"row_count", len(repositoryRefRows),
		)
	}

	// Process file records: accumulate tombstone keys for batched deletes,
	// then batch upserts.
	var fileUpserts []preparedFileRow
	var deletedFilePaths []string
	var purgeEntityPaths []string
	for _, record := range cloned.Records {
		if strings.TrimSpace(record.Path) == "" {
			return contentpkg.Result{}, fmt.Errorf("content record path is required")
		}

		if record.Deleted {
			deletedFilePaths = append(deletedFilePaths, record.Path)
			result.DeletedCount++
			continue
		}

		// Validate and prepare row for batching
		contentHash, err := fileContentHash(record)
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("derive content hash for %q: %w", record.Path, err)
		}

		commitSHA, err := optionalMetadataText(record.Metadata, "commit_sha")
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("commit_sha metadata for %q: %w", record.Path, err)
		}
		language, err := optionalMetadataText(record.Metadata, "language")
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("language metadata for %q: %w", record.Path, err)
		}
		artifactType, err := optionalMetadataText(record.Metadata, "artifact_type")
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("artifact_type metadata for %q: %w", record.Path, err)
		}
		templateDialect, err := optionalMetadataText(record.Metadata, "template_dialect")
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("template_dialect metadata for %q: %w", record.Path, err)
		}
		iacRelevant, err := optionalMetadataBool(record.Metadata, "iac_relevant")
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("iac_relevant metadata for %q: %w", record.Path, err)
		}

		if record.PurgeEntities {
			purgeEntityPaths = append(purgeEntityPaths, record.Path)
		}

		fileUpserts = append(fileUpserts, preparedFileRow{
			repoID:          cloned.RepoID,
			path:            record.Path,
			commitSHA:       commitSHA,
			body:            record.Body,
			installNames:    record.InstallNames,
			contentHash:     contentHash,
			lineCount:       lineCount(record.Body),
			language:        language,
			artifactType:    artifactType,
			templateDialect: templateDialect,
			iacRelevant:     iacRelevant,
		})
	}

	// Batch-delete tombstoned content_entities, content_file_references,
	// and content_files rows so N deleted records go from 3N round trips
	// to ≤ 3 batches (one per table, chunked at contentFileBatchSize).
	// Order matches the per-row path: entities → references → files.
	//
	// PurgeEntityPaths and deletedFilePaths are unioned for the entity
	// batch: both use the same (repo_id, relative_path) key.
	//
	// A full snapshot also removes every stored path it does not carry: it has
	// no tombstone for a path an earlier, never-activated generation wrote
	// (#7447 item 5). Those paths take the same three deletes as a tombstone.
	reapStart := time.Now()
	stalePaths, err := w.staleContentFilePaths(ctx, cloned)
	if err != nil {
		return contentpkg.Result{}, err
	}
	if cloned.FullSnapshot {
		w.logStage(
			ctx, cloned, "reap_stale_files", reapStart,
			"stale_file_count", len(stalePaths),
		)
	}
	deletedFilePaths = append(deletedFilePaths, stalePaths...)
	// The infra read model is derived from the paths of cloned.Records, so a
	// reaped path must be among them as a deleted record. Without it the path's
	// content_entities rows go and its infra_resource_entities rows stay, with
	// nothing marking the repository dirty (#7447 review).
	for _, path := range stalePaths {
		cloned.Records = append(cloned.Records, contentpkg.Record{Path: path, Deleted: true})
	}

	allEntityDeletePaths := make([]string, 0, len(deletedFilePaths)+len(purgeEntityPaths))
	allEntityDeletePaths = append(allEntityDeletePaths, deletedFilePaths...)
	allEntityDeletePaths = append(allEntityDeletePaths, purgeEntityPaths...)
	if err := w.deleteContentEntityPathsBatch(ctx, cloned.RepoID, allEntityDeletePaths); err != nil {
		return contentpkg.Result{}, err
	}
	if err := w.deleteContentReferencePathsBatch(ctx, cloned.RepoID, deletedFilePaths); err != nil {
		return contentpkg.Result{}, err
	}
	if err := w.deleteContentFilesBatch(ctx, cloned.RepoID, deletedFilePaths); err != nil {
		return contentpkg.Result{}, err
	}
	w.logStage(
		ctx, cloned, "prepare_files", filePrepareStart,
		"row_count", len(fileUpserts),
		"deleted_count", result.DeletedCount,
	)

	// Batch upsert file records
	fileUpsertStart := time.Now()
	fileObservation := w.newFileUpsertObservation(cloned.FullSnapshot)
	if err := w.upsertContentFileBatches(ctx, fileUpserts, indexedAt, cloned.GenerationID, fileObservation); err != nil {
		return contentpkg.Result{}, err
	}
	w.logStage(
		ctx, cloned, "upsert_files", fileUpsertStart,
		append([]any{
			"row_count", len(fileUpserts),
			"batch_count", contentBatchCount(len(fileUpserts), contentFileBatchSize),
		}, fileObservation.stageAttrs()...)...,
	)

	// Process entity records: accumulate tombstone entity IDs for
	// batched deletes, then batch upserts.
	entityPrepareStart := time.Now()
	var entityUpserts []preparedEntityRow
	var deletedEntityIDs []string
	for _, entity := range cloned.Entities {
		if strings.TrimSpace(entity.EntityID) == "" {
			return contentpkg.Result{}, fmt.Errorf("content entity id is required")
		}
		if strings.TrimSpace(entity.Path) == "" {
			return contentpkg.Result{}, fmt.Errorf("content entity path is required")
		}
		if strings.TrimSpace(entity.EntityType) == "" {
			return contentpkg.Result{}, fmt.Errorf("content entity type is required for %q", entity.EntityID)
		}
		if strings.TrimSpace(entity.EntityName) == "" {
			return contentpkg.Result{}, fmt.Errorf("content entity name is required for %q", entity.EntityID)
		}
		if entity.StartLine <= 0 {
			return contentpkg.Result{}, fmt.Errorf("content entity start line is required for %q", entity.EntityID)
		}

		endLine := entity.EndLine
		if endLine < entity.StartLine {
			endLine = entity.StartLine
		}
		sourceCache := entity.SourceCache

		if entity.Deleted {
			deletedEntityIDs = append(deletedEntityIDs, entity.EntityID)
			result.DeletedCount++
			continue
		}

		// Validate and prepare row for batching. The persisted copy drops
		// the parser fingerprint keys (#7172); the side-table row below
		// still derives from the untouched in-memory metadata.
		metadataJSON, err := metadataJSON(persistedEntityMetadata(entity.Metadata))
		if err != nil {
			return contentpkg.Result{}, fmt.Errorf("marshal content entity metadata for %q: %w", entity.EntityID, err)
		}

		entityUpserts = append(entityUpserts, preparedEntityRow{
			entityID:        entity.EntityID,
			repoID:          cloned.RepoID,
			path:            entity.Path,
			entityType:      entity.EntityType,
			entityName:      entity.EntityName,
			startLine:       entity.StartLine,
			endLine:         endLine,
			startByte:       optionalInt(entity.StartByte),
			endByte:         optionalInt(entity.EndByte),
			language:        optionalString(entity.Language),
			artifactType:    optionalString(entity.ArtifactType),
			templateDialect: optionalString(entity.TemplateDialect),
			iacRelevant:     optionalBool(entity.IACRelevant),
			sourceCache:     sourceCache,
			metadataJSON:    metadataJSON,
			fingerprint:     fingerprintRowFromMetadata(entity.EntityID, cloned.RepoID, entity.Metadata),
		})
	}

	// Batch-delete tombstoned content_entities by entity_id so N
	// entity.Deleted records go from N round trips to ≤ 1 batch
	// (chunked at contentFileBatchSize).
	if err := w.deleteContentEntityIDsBatch(ctx, cloned.RepoID, deletedEntityIDs); err != nil {
		return contentpkg.Result{}, err
	}
	// Deduplicate by entity_id before fan-out. content_entities has
	// entity_id as its PRIMARY KEY (see upsertContentEntityQuery's
	// ON CONFLICT (entity_id) clause in content_writer_sql.go), so
	// duplicate entity_id rows in entityUpserts would either trip
	// SQLSTATE 21000 inside one batch ("ON CONFLICT DO UPDATE command
	// cannot affect row a second time") or produce race-determined
	// last-writer-wins across parallel batches. Mirror deduplicateEnvelopes
	// (facts/store/store.go) by keeping the last occurrence so callers see the same
	// "later in input wins" outcome the prior serial path achieved via
	// row-level lock contention.
	entityUpserts = deduplicateEntityRows(entityUpserts)
	w.logStage(
		ctx, cloned, "prepare_entities", entityPrepareStart,
		"row_count", len(entityUpserts),
		"deleted_count", result.DeletedCount,
	)

	// Batch upsert entity records, then reap any content_entities row an
	// identity churn or removal left stale (see upsertAndReapEntities).
	fingerprintsChanged, err := w.upsertAndReapEntities(ctx, cloned, entityUpserts, indexedAt)
	if err != nil {
		return contentpkg.Result{}, err
	}
	result.FingerprintsChanged = fingerprintsChanged

	// Mirror the committed content_entities state of every touched path into
	// the infra read model; see deriveInfraInventory.
	if err := w.deriveInfraInventory(ctx, cloned); err != nil {
		return contentpkg.Result{}, err
	}

	// Refresh the per-repository coverage summary rollup whenever files or
	// entities changed so get_repo_summary serves O(1) PK lookups without
	// scanning content_files / content_entities on the request path (#12420).
	if len(cloned.Records) > 0 || len(cloned.Entities) > 0 || cloned.FullSnapshot {
		if err := w.refreshCoverageSummary(ctx, cloned, indexedAt); err != nil {
			return contentpkg.Result{}, err
		}
	}

	// Derive the repository's stored config-artifact rows from the committed
	// content, last of all (#8155). The derive never fails the Write; see
	// deriveConfigArtifacts.
	w.deriveConfigArtifacts(ctx, cloned)

	return result, nil
}

func (w ContentWriter) refreshCoverageSummary(
	ctx context.Context,
	materialization contentpkg.Materialization,
	updatedAt time.Time,
) error {
	start := time.Now()
	if _, err := w.database.ExecContext(ctx, upsertRepositoryContentCoverageSummaryQuery, materialization.RepoID, updatedAt); err != nil {
		return fmt.Errorf("refresh repository content coverage summary for %q: %w", materialization.RepoID, err)
	}
	w.logStage(ctx, materialization, "refresh_coverage_summary", start)
	return nil
}

func (w ContentWriter) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

// effectiveEntityBatchSize returns the configured entity batch size or the safe default.
func (w ContentWriter) effectiveEntityBatchSize() int {
	if w.entityBatchSize > 0 {
		return w.entityBatchSize
	}
	return contentEntityBatchSize
}

// logStage records the coarse write-stage ledger for repo-scale content-store diagnosis.
func (w ContentWriter) logStage(
	ctx context.Context,
	materialization contentpkg.Materialization,
	stage string,
	start time.Time,
	attrs ...any,
) {
	if w.Logger == nil {
		return
	}
	logAttrs := []any{
		"stage", stage,
		"scope_id", materialization.ScopeID,
		"generation_id", materialization.GenerationID,
		"repo_id", materialization.RepoID,
		"duration_seconds", time.Since(start).Seconds(),
	}
	logAttrs = append(logAttrs, attrs...)
	w.Logger.InfoContext(ctx, "content writer stage completed", logAttrs...)
}

// contentBatchCount returns how many bounded INSERT statements a row set needs.
func contentBatchCount(rowCount, batchSize int) int {
	if rowCount <= 0 || batchSize <= 0 {
		return 0
	}
	return (rowCount + batchSize - 1) / batchSize
}

// upsertContentFileBatches and upsertContentEntityBatches live in
// content_writer_upserts.go so this file stays focused on the
// ContentWriter type, Write, and small helpers.
