// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func execUpsertEntitiesBatch(ctx context.Context, exec db.Executor, write GenerationWrite, batch []Entity) (int64, error) {
	cols := make([]array.StringArray, 21)
	for i := range cols {
		cols[i] = make(array.StringArray, len(batch))
	}
	for i, e := range batch {
		summary, err := marshalJSON(e.MetadataSummary, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal entity metadata_summary for %s/%s: %w", e.EntityKind, e.EntityID, err)
		}
		values := []string{
			write.ScopeID, e.EntityKind, e.EntityID, e.GenerationID, strconv.FormatInt(e.FencingToken, 10),
			e.Provider, e.Name, e.Description, e.ServiceID, e.ServiceName,
			e.EscalationPolicyID, e.EscalationPolicyName, e.VendorID, e.VendorName, e.ServiceType,
			e.SupportingServiceID, jsonStrings(e.TeamIDs), jsonStrings(e.TeamNames), e.SanitizedHTMLURL, summary,
			e.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
		for c, v := range values {
			cols[c][i] = v
		}
	}
	args := make([]any, len(cols))
	for i := range cols {
		args[i] = cols[i]
	}
	res, err := exec.ExecContext(ctx, upsertEntitiesSQL, args...)
	if err != nil {
		return 0, fmt.Errorf("upsert pagerduty_entities_current batch (%d rows): %w", len(batch), err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read pagerduty_entities_current upsert row count: %w", err)
	}
	return affected, nil
}

func execUpsertIncidentsBatch(ctx context.Context, exec db.Executor, write GenerationWrite, batch []Incident) (int64, error) {
	cols := make([]array.StringArray, 25)
	for i := range cols {
		cols[i] = make(array.StringArray, len(batch))
	}
	for i, inc := range batch {
		alertsJSON, err := marshalAlerts(inc.TriggeringAlerts)
		if err != nil {
			return 0, fmt.Errorf("marshal triggering_alerts for %s/%s: %w", inc.Provider, inc.IncidentID, err)
		}
		summary, err := marshalJSON(inc.MetadataSummary, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal incident metadata_summary for %s/%s: %w", inc.Provider, inc.IncidentID, err)
		}
		values := []string{
			write.ScopeID, inc.Provider, inc.IncidentID, inc.GenerationID, strconv.FormatInt(inc.FencingToken, 10),
			inc.IncidentNumber, inc.Title, inc.Status, inc.Severity, inc.Urgency,
			inc.ServiceID, inc.ServiceName, inc.EscalationPolicyID, inc.EscalationPolicyName, jsonStrings(inc.TeamIDs),
			jsonStrings(inc.TeamNames), strconv.FormatInt(int64(inc.AlertCount), 10), inc.TriggeredByRule, inc.SanitizedHTMLURL, alertsJSON,
			summary, optionalTime(inc.CreatedAt), optionalTime(inc.IncidentUpdatedAt), optionalTime(inc.ResolvedAt), inc.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
		for c, v := range values {
			cols[c][i] = v
		}
	}
	args := make([]any, len(cols))
	for i := range cols {
		args[i] = cols[i]
	}
	res, err := exec.ExecContext(ctx, upsertIncidentsSQL, args...)
	if err != nil {
		return 0, fmt.Errorf("upsert incidents_current batch (%d rows): %w", len(batch), err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read incidents_current upsert row count: %w", err)
	}
	return affected, nil
}

func execEntityDeletions(ctx context.Context, exec db.Executor, scopeID string, generationID string, dels []EntityDeletion) (int64, error) {
	kinds := make(array.StringArray, len(dels))
	ids := make(array.StringArray, len(dels))
	gens := make(array.StringArray, len(dels))
	tokens := make(array.StringArray, len(dels))
	observed := make(array.StringArray, len(dels))
	for i, d := range dels {
		kinds[i] = strings.TrimSpace(d.EntityKind)
		ids[i] = strings.TrimSpace(d.EntityID)
		gens[i] = rowFence(d.GenerationID, d.FencingToken, d.ObservedAt, generationID).GenerationID
		tokens[i] = strconv.FormatInt(d.FencingToken, 10)
		observed[i] = d.ObservedAt.UTC().Format(time.RFC3339Nano)
	}
	res, err := exec.ExecContext(ctx, deleteEntityTombstonesSQL, scopeID, kinds, ids, gens, tokens, observed)
	if err != nil {
		return 0, fmt.Errorf("delete tombstoned pagerduty_entities_current rows: %w", err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read pagerduty_entities_current tombstone row count: %w", err)
	}
	return deleted, nil
}

func execIncidentDeletions(ctx context.Context, exec db.Executor, scopeID string, generationID string, dels []IncidentDeletion) (int64, error) {
	providers := make(array.StringArray, len(dels))
	ids := make(array.StringArray, len(dels))
	gens := make(array.StringArray, len(dels))
	tokens := make(array.StringArray, len(dels))
	observed := make(array.StringArray, len(dels))
	for i, d := range dels {
		providers[i] = strings.TrimSpace(d.Provider)
		ids[i] = strings.TrimSpace(d.IncidentID)
		gens[i] = rowFence(d.GenerationID, d.FencingToken, d.ObservedAt, generationID).GenerationID
		tokens[i] = strconv.FormatInt(d.FencingToken, 10)
		observed[i] = d.ObservedAt.UTC().Format(time.RFC3339Nano)
	}
	res, err := exec.ExecContext(ctx, deleteIncidentTombstonesSQL, scopeID, providers, ids, gens, tokens, observed)
	if err != nil {
		return 0, fmt.Errorf("delete tombstoned incidents_current rows: %w", err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read incidents_current tombstone row count: %w", err)
	}
	return deleted, nil
}

func execPrune(
	ctx context.Context,
	tx db.ExecQueryer,
	write GenerationWrite,
	entities []Entity,
	incidents []Incident,
	active bool,
) (int64, int64, string, string, error) {
	watermark := write.PruneWatermark
	if watermark.IsZero() {
		found, ok, err := generationWatermark(ctx, tx, write.ScopeID, write.GenerationID)
		if err != nil {
			return 0, 0, "", "", err
		}
		if !ok {
			return 0, 0, PruneStatusNoWatermark, "", nil
		}
		watermark = found
	}
	token, source := write.FencingToken, PruneFenceSourceWrite
	if !write.HasFencingToken && write.FencingToken <= 0 {
		fence, ok, err := generationCommitFence(ctx, tx, write.ScopeID, write.GenerationID)
		if err != nil {
			return 0, 0, "", "", err
		}
		token, source = fence, PruneFenceSourceCommitFence
		if !ok {
			if !active {
				return 0, 0, PruneStatusNotActive, "", nil
			}
			source = PruneFenceSourceWatermarkOnly
		}
	}

	eKinds := make(array.StringArray, len(entities))
	eIDs := make(array.StringArray, len(entities))
	for i, e := range entities {
		eKinds[i] = e.EntityKind
		eIDs[i] = e.EntityID
	}
	eQuery, eArgs := pruneAbsentEntitiesSQL, []any{write.ScopeID, eKinds, eIDs, write.GenerationID, token, watermark.UTC()}
	if source == PruneFenceSourceWatermarkOnly {
		eQuery, eArgs = pruneAbsentEntitiesByWatermarkSQL, []any{write.ScopeID, eKinds, eIDs, watermark.UTC()}
	}
	eRes, err := tx.ExecContext(ctx, eQuery, eArgs...)
	if err != nil {
		return 0, 0, "", "", fmt.Errorf("prune absent pagerduty_entities_current rows (%s): %w", source, err)
	}
	ePruned, err := eRes.RowsAffected()
	if err != nil {
		return 0, 0, "", "", fmt.Errorf("read pagerduty_entities_current prune row count: %w", err)
	}

	iProviders := make(array.StringArray, len(incidents))
	iIDs := make(array.StringArray, len(incidents))
	for i, inc := range incidents {
		iProviders[i] = inc.Provider
		iIDs[i] = inc.IncidentID
	}
	iQuery, iArgs := pruneAbsentIncidentsSQL, []any{write.ScopeID, iProviders, iIDs, write.GenerationID, token, watermark.UTC()}
	if source == PruneFenceSourceWatermarkOnly {
		iQuery, iArgs = pruneAbsentIncidentsByWatermarkSQL, []any{write.ScopeID, iProviders, iIDs, watermark.UTC()}
	}
	iRes, err := tx.ExecContext(ctx, iQuery, iArgs...)
	if err != nil {
		return 0, 0, "", "", fmt.Errorf("prune absent incidents_current rows (%s): %w", source, err)
	}
	iPruned, err := iRes.RowsAffected()
	if err != nil {
		return 0, 0, "", "", fmt.Errorf("read incidents_current prune row count: %w", err)
	}

	return ePruned, iPruned, PruneStatusApplied, source, nil
}

func generationCommitFence(ctx context.Context, q db.Queryer, scopeID, generationID string) (int64, bool, error) {
	rows, err := q.QueryContext(ctx, generationCommitFenceSQL, generationID, scopeID)
	if err != nil {
		return 0, false, fmt.Errorf("read pagerduty entities commit fence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, false, fmt.Errorf("iterate pagerduty entities commit fence: %w", err)
		}
		return 0, false, nil
	}
	var fence sql.NullInt64
	if err := rows.Scan(&fence); err != nil {
		return 0, false, fmt.Errorf("scan pagerduty entities commit fence: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("iterate pagerduty entities commit fence: %w", err)
	}
	return fence.Int64, fence.Valid, nil
}

func activeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read pagerduty entities active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate pagerduty entities active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan pagerduty entities active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate pagerduty entities active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

func generationWatermark(ctx context.Context, q db.Queryer, scopeID, generationID string) (time.Time, bool, error) {
	rows, err := q.QueryContext(ctx, generationWatermarkSQL, scopeID, generationID)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read pagerduty entities generation watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return time.Time{}, false, fmt.Errorf("iterate pagerduty entities generation watermark: %w", err)
		}
		return time.Time{}, false, nil
	}
	var observed time.Time
	if err := rows.Scan(&observed); err != nil {
		return time.Time{}, false, fmt.Errorf("scan pagerduty entities generation watermark: %w", err)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("iterate pagerduty entities generation watermark: %w", err)
	}
	return observed, !observed.IsZero(), nil
}

func optionalTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func jsonStrings(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func marshalAlerts(alerts []TriggeringAlertSummary) (string, error) {
	if len(alerts) == 0 {
		return "[]", nil
	}
	encoded, err := json.Marshal(alerts)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func marshalJSON(value map[string]any, empty string) (string, error) {
	if len(value) == 0 {
		return empty, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
