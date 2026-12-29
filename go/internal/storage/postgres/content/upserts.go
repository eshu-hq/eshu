// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"crypto/sha1" // #nosec G505 -- non-cryptographic content-addressing digest for body deduplication, not a security primitive
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// upsertContentFileBatches persists file records using batched multi-row
// INSERT statements. File batches stay serial: each batch deletes
// content_reference rows for its paths immediately before the file INSERT,
// and the existing exec-order test (TestContentWriterBatchesLargeFileSet)
// asserts the strict [delete, insert] interleaving per batch. The serial
// loop costs little at repo scale (Kubernetes had ~40 file batches), so
// the parallel-batch optimization is reserved for the entity path where
// the K8s gate miss actually lives.
//
// Every batch is pre-read against the stored rows before the upsert, and the
// classification routes unchanged rows to the metadata-only UPDATE (#8942);
// obs, when non-nil, only adds counting the outcomes after it succeeds (#8950).
func (w ContentWriter) upsertContentFileBatches(ctx context.Context, rows []preparedFileRow, indexedAt time.Time, generationID string, obs *fileUpsertObservation) error {
	for i := 0; i < len(rows); i += contentFileBatchSize {
		end := i + contentFileBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := w.upsertObservedContentFileBatch(ctx, rows[i:end], indexedAt, generationID, obs); err != nil {
			return err
		}
	}
	return nil
}

// upsertContentFileBatch inserts one batch of file records using a multi-row
// INSERT query, without outcome classification.
func (w ContentWriter) upsertContentFileBatch(ctx context.Context, batch []preparedFileRow, indexedAt time.Time, generationID string) error {
	return w.upsertObservedContentFileBatch(ctx, batch, indexedAt, generationID, nil)
}

// upsertObservedContentFileBatch is upsertContentFileBatch plus the #8950
// outcome counters. The pre-read runs on every batch and drives the #8942
// two-statement write; obs non-nil only counts the classified outcomes once
// the upsert succeeded.
func (w ContentWriter) upsertObservedContentFileBatch(ctx context.Context, batch []preparedFileRow, indexedAt time.Time, generationID string, obs *fileUpsertObservation) error {
	if len(batch) == 0 {
		return nil
	}

	// A (repo_id, relative_path) key may appear once per multi-row upsert: it is
	// the conflict target, Postgres rejects a second copy ("cannot affect row a
	// second time"), and the conflict-clause guard (#8915) would otherwise accept
	// a duplicate over a stored row and let the last copy win silently. Reject it
	// before any statement runs. The key is the pair, not the path: rows carry
	// their own repoID, and the same path under two repositories is two rows.
	type fileKey struct{ repoID, path string }
	seen := make(map[fileKey]struct{}, len(batch))
	for _, row := range batch {
		key := fileKey{repoID: row.repoID, path: row.path}
		if _, dup := seen[key]; dup {
			return fmt.Errorf("upsert content_files batch (%d files): duplicate path %q for repo %q in one batch", len(batch), row.path, row.repoID)
		}
		seen[key] = struct{}{}
	}

	if err := w.deleteContentReferenceBatch(ctx, batch); err != nil {
		return err
	}

	// Blank writing generations bind NULL through the shared tag rule.
	tag := contentFileTagParam(generationID)

	// Two-statement writer (#8950 prototype, always on since #8942): the
	// pre-read drives every batch, and rows it classified as metadata_only go
	// through the metadata-only UPDATE, which leaves content and indexed_at
	// alone so the update stays HOT. The UPDATE reports the keys it touched;
	// every other metadata-classified row falls through to the guarded upsert,
	// which is the last-writer-wins backstop for a concurrent edit between
	// the pre-read and the UPDATE. Only a batch whose pre-read failed keeps
	// the single statement. The whole unit runs under the write-conflict retry: the two
	// statements take locks over snapshot-dependent subsets, so concurrent
	// writers for the same keys can deadlock where the single statement never
	// did.
	var outcomes []fileOutcome
	var unclassifiedReason string
	if err := w.retryContentFileWriteConflicts(ctx, batch, func() error {
		var attemptErr error
		outcomes, unclassifiedReason, attemptErr = w.classifyAndWriteFileBatch(ctx, obs, batch, indexedAt, tag)
		return attemptErr
	}); err != nil {
		return err
	}
	w.recordFileUpsertOutcomes(ctx, obs, batch, outcomes, unclassifiedReason)

	if err := w.upsertContentReferenceBatch(ctx, batch, indexedAt); err != nil {
		return err
	}

	return nil
}

// upsertContentEntityBatches persists entity records using batched multi-row
// INSERT statements. Batches are dispatched to a bounded worker pool so a
// repo-scale projection (e.g. 463k Kubernetes content_entity rows produced
// 1,544 batches of 300 rows; serial wall ~9.3 min before #161 follow-up)
// is not serialized behind a single Postgres connection. Each batch is one
// INSERT ... ON CONFLICT and entity_id is unique per
// repo_id+path+kind+identifier within a Materialization, so concurrent
// batches do not contend on the same row. See runConcurrentBatches in
// content_writer_batch.go for the worker-count and safety contract.
func (w ContentWriter) upsertContentEntityBatches(ctx context.Context, rows []preparedEntityRow, indexedAt time.Time) error {
	batchSize := w.effectiveEntityBatchSize()
	return runConcurrentBatches(ctx, len(rows), batchSize, w.effectiveBatchConcurrency(), func(c context.Context, start, end int) error {
		return w.upsertContentEntityBatch(c, rows[start:end], indexedAt)
	})
}

// upsertContentEntityBatch inserts one batch of entity records using a multi-row INSERT query.
func (w ContentWriter) upsertContentEntityBatch(ctx context.Context, batch []preparedEntityRow, indexedAt time.Time) error {
	if len(batch) == 0 {
		return nil
	}

	args := make([]any, 0, len(batch)*columnsPerContentEntity)
	var values strings.Builder

	for i, row := range batch {
		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerContentEntity
		fmt.Fprintf(
			&values,
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d::jsonb, $%d)",
			offset+1, offset+2, offset+3, offset+4, offset+5,
			offset+6, offset+7, offset+8, offset+9, offset+10,
			offset+11, offset+12, offset+13, offset+14, offset+15, offset+16,
		)

		args = append(
			args,
			row.entityID,
			row.repoID,
			row.path,
			row.entityType,
			row.entityName,
			row.startLine,
			row.endLine,
			row.startByte,
			row.endByte,
			row.language,
			row.artifactType,
			row.templateDialect,
			row.iacRelevant,
			row.sourceCache,
			row.metadataJSON,
			indexedAt,
		)
	}

	query := upsertContentEntityBatchPrefix + values.String() + upsertContentEntityBatchSuffix

	if _, err := w.database.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert content_entities batch (%d entities): %w", len(batch), err)
	}

	return nil
}

// deriveInfraInventory re-derives the infra_resource_entities rows (#6793) of
// every path this Write touched: every file record, deleted or not, and every
// entity record, deleted or not. It runs last, after the file and entity
// upserts, the reap, and every tombstone delete, so it reads exactly the
// content_entities state this Write committed. A path whose infra entities
// were all removed therefore ends with no read-model rows, which is how file
// tombstones, PurgeEntities, entity tombstones, and the stale-entity reap all
// reach the table without separate mirror statements.
//
// A derive failure fails the Write. The projector retries the whole
// generation, and the derive is idempotent, so a retry converges.
func (w ContentWriter) deriveInfraInventory(ctx context.Context, materialization contentpkg.Materialization) error {
	change := inventory.Change{
		Paths: make([]string, 0, len(materialization.Records)+len(materialization.Entities)),
	}
	for _, record := range materialization.Records {
		change.Paths = append(change.Paths, record.Path)
	}
	for _, entity := range materialization.Entities {
		change.Paths = append(change.Paths, entity.Path)
		if entity.Deleted {
			change.DeletedEntityIDs = append(change.DeletedEntityIDs, entity.EntityID)
		}
	}
	start := time.Now()
	stats, err := inventory.Mirror(ctx, w.database, inventory.Target{
		RepoID:       materialization.RepoID,
		ScopeID:      materialization.ScopeID,
		GenerationID: materialization.GenerationID,
	}, change)
	if inventory.IsNotInstalled(err) {
		// Migration 109 is not applied yet. The content rows are committed and
		// nothing reads the missing table: readers stay on the graph until
		// the backfill marker exists, and the backfill re-derives every
		// repository once the table does. Failing here would dead-letter every
		// projection for the rollout window.
		w.recordDerive(ctx, "skipped_not_installed")
		if w.Logger != nil {
			w.Logger.WarnContext(ctx, "infra read model not installed; derive skipped",
				"event_name", "infra_inventory.derive.skipped_not_installed",
				"repo_id", materialization.RepoID, "scope_id", materialization.ScopeID)
		}
		return nil
	}
	if err != nil {
		w.recordDerive(ctx, "error")
		return err
	}
	if stats.UnfencedSession {
		// The derive succeeded, but this binary's connection lacks the
		// derive-aware writer setting (a pooler dropped the SET), so the fence
		// marked its content writes and readers stay on the graph until the
		// reducer's reconcile repairs them.
		w.recordDerive(ctx, "ok_unfenced_session")
		if w.Logger != nil {
			w.Logger.ErrorContext(ctx, "infra read model derive ran on a connection without the writer session setting",
				"event_name", "infra_inventory.derive.unfenced_session",
				"repo_id", materialization.RepoID, "scope_id", materialization.ScopeID,
				"hint", "a connection pooler must forward eshu.infra_inventory_writer; see the infra read model runbook")
		}
	} else {
		w.recordDerive(ctx, "ok")
	}
	w.logStage(
		ctx, materialization, "derive_infra_inventory", start,
		"path_count", len(change.Paths),
		"deleted_entity_count", len(change.DeletedEntityIDs),
		"rows_deleted", stats.Deleted,
		"rows_inserted", stats.Inserted,
	)
	return nil
}

func (w ContentWriter) recordDerive(ctx context.Context, outcome string) {
	if w.instruments == nil || w.instruments.InfraInventoryDerives == nil {
		return
	}
	w.instruments.InfraInventoryDerives.Add(ctx, 1, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}

// Value-normalization helpers shared by ContentWriter.Write: content digests,
// line counts, and the optional-column coercions that turn empty metadata into
// SQL NULL. They live here rather than in content/writer.go to keep that file
// under the 500-line cap.

func fileContentHash(record contentpkg.Record) (string, error) {
	if strings.TrimSpace(record.Digest) != "" {
		return record.Digest, nil
	}

	sum := sha1.Sum([]byte(record.Body)) // #nosec G401 -- non-cryptographic body deduplication digest, not a security primitive
	return hex.EncodeToString(sum[:]), nil
}

func lineCount(contentText string) int {
	if contentText == "" {
		return 0
	}

	count := strings.Count(contentText, "\n")
	if strings.HasSuffix(contentText, "\n") {
		return count
	}

	return count + 1
}

func optionalMetadataText(metadata map[string]string, key string) (any, error) {
	if len(metadata) == 0 {
		return nil, nil
	}

	value, ok := metadata[key]
	if !ok {
		return nil, nil
	}

	text := strings.TrimSpace(value)
	if text == "" {
		return nil, nil
	}

	return text, nil
}

func optionalMetadataBool(metadata map[string]string, key string) (any, error) {
	if len(metadata) == 0 {
		return nil, nil
	}

	value, ok := metadata[key]
	if !ok {
		return nil, nil
	}

	text := strings.TrimSpace(value)
	if text == "" {
		return nil, nil
	}

	parsed, err := strconv.ParseBool(text)
	if err != nil {
		return nil, fmt.Errorf("parse %s %q as bool: %w", key, value, err)
	}

	return parsed, nil
}

func metadataJSON(metadata map[string]any) ([]byte, error) {
	if len(metadata) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(metadata)
}

func optionalString(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}

	return trimmed
}

func optionalInt(value *int) any {
	if value == nil {
		return nil
	}

	return *value
}

func optionalBool(value *bool) any {
	if value == nil {
		return nil
	}

	return *value
}
