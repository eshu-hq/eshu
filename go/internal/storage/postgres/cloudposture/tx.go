// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

type scopeGenerationTx struct {
	ctx        context.Context
	tx         db.Transaction
	activeID   string
	superseded bool
}

func beginScopeGenerationTx(
	ctx context.Context,
	database db.ExecQueryer,
	summary string,
	lockNamespace string,
	scopeID string,
	generationID string,
) (scopeGenerationTx, error) {
	if database == nil {
		return scopeGenerationTx{}, fmt.Errorf("%s database is required", lockNamespace)
	}
	if scopeID == "" || generationID == "" {
		return scopeGenerationTx{}, fmt.Errorf("%s write requires scope_id and generation_id", lockNamespace)
	}
	beginner, ok := database.(db.Beginner)
	if !ok {
		return scopeGenerationTx{}, ErrTransactionRequired
	}

	txCtx := db.WithQuerySummary(ctx, summary)
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return scopeGenerationTx{}, fmt.Errorf("begin %s transaction: %w", lockNamespace, err)
	}

	if _, err := tx.ExecContext(txCtx, lockScopeSQL, lockNamespace+"|"+scopeID); err != nil {
		_ = tx.Rollback()
		return scopeGenerationTx{}, fmt.Errorf("lock %s scope: %w", lockNamespace, err)
	}

	activeID, err := activeGeneration(txCtx, tx, scopeID)
	if err != nil {
		_ = tx.Rollback()
		return scopeGenerationTx{}, err
	}
	if activeID != "" && activeID != generationID {
		_ = tx.Rollback()
		return scopeGenerationTx{superseded: true, activeID: activeID}, nil
	}
	return scopeGenerationTx{ctx: txCtx, tx: tx, activeID: activeID}, nil
}

func activeGeneration(ctx context.Context, tx db.Transaction, scopeID string) (string, error) {
	rows, err := tx.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read active generation for scope %q: %w", scopeID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read active generation for scope %q: %w", scopeID, err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan active generation for scope %q: %w", scopeID, err)
	}
	return strings.TrimSpace(active.String), nil
}

type pruneFence struct {
	generationID string
	hasToken     bool
	token        int64
	watermark    time.Time
	source       string
	skip         bool
}

// rowFence builds the generation-aware fence for one candidate row. An
// empty generationID resolves to the write's generation, so a row binds
// its own fact's generation when the caller stamps one.
func rowFence(generationID string, token int64, observedAt time.Time, writeGenerationID string) fenced.Fence {
	return fenced.Fence{
		GenerationID: strings.TrimSpace(generationID),
		Token:        token,
		ObservedAt:   observedAt,
	}.OrGeneration(writeGenerationID)
}

// fenceWinsOrEqual reports whether incoming outranks or equals existing
// under the generation-aware fence, so an identical replay replaces the
// prior candidate and converges.
func fenceWinsOrEqual(incoming, existing fenced.Fence) bool {
	return !existing.After(incoming)
}

func resolvePruneFence(
	ctx context.Context,
	tx db.Transaction,
	scopeID string,
	generationID string,
	hasToken bool,
	token int64,
	watermark time.Time,
	isActiveGen bool,
) (pruneFence, error) {
	if watermark.IsZero() {
		wm, err := loadGenerationWatermark(ctx, tx, scopeID, generationID)
		if err != nil {
			return pruneFence{}, err
		}
		watermark = wm
	}
	if watermark.IsZero() {
		return pruneFence{skip: true}, nil
	}
	watermark = watermark.UTC()

	if hasToken {
		return pruneFence{
			generationID: generationID,
			hasToken:     true,
			token:        token,
			watermark:    watermark,
			source:       PruneFenceSourceBatch,
		}, nil
	}

	maxFence, err := loadGenerationCommitFence(ctx, tx, scopeID, generationID)
	if err != nil {
		return pruneFence{}, err
	}
	if maxFence.Valid {
		return pruneFence{
			generationID: generationID,
			hasToken:     true,
			token:        maxFence.Int64,
			watermark:    watermark,
			source:       PruneFenceSourceCommitFence,
		}, nil
	}
	if !isActiveGen {
		return pruneFence{skip: true}, nil
	}
	return pruneFence{
		generationID: generationID,
		hasToken:     false,
		watermark:    watermark,
		source:       PruneFenceSourceGenWatermark,
	}, nil
}

func loadGenerationCommitFence(ctx context.Context, tx db.Transaction, scopeID, generationID string) (sql.NullInt64, error) {
	rows, err := tx.QueryContext(ctx, generationCommitFenceSQL, generationID, scopeID)
	if err != nil {
		return sql.NullInt64{}, fmt.Errorf("read generation commit fence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return sql.NullInt64{}, rows.Err()
	}
	var maxFence sql.NullInt64
	if err := rows.Scan(&maxFence); err != nil {
		return sql.NullInt64{}, fmt.Errorf("scan generation commit fence: %w", err)
	}
	return maxFence, nil
}

func loadGenerationWatermark(ctx context.Context, tx db.Transaction, scopeID, generationID string) (time.Time, error) {
	rows, err := tx.QueryContext(ctx, generationWatermarkSQL, scopeID, generationID)
	if err != nil {
		return time.Time{}, fmt.Errorf("read generation watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return time.Time{}, rows.Err()
	}
	var observed sql.NullTime
	if err := rows.Scan(&observed); err != nil {
		return time.Time{}, fmt.Errorf("scan generation watermark: %w", err)
	}
	if !observed.Valid {
		return time.Time{}, nil
	}
	return observed.Time.UTC(), nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return DefaultQueryLimit
	}
	if limit > MaxQueryLimit {
		return MaxQueryLimit
	}
	return limit
}

func clampOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

func marshalStringSliceJSON(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func marshalInt32SliceJSON(values []int32) string {
	if len(values) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func marshalStringMapJSON(values map[string]string) string {
	if len(values) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func nullableTimeString(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func nullableBoolString(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "true"
	}
	return "false"
}

func appendEqCond(b *strings.Builder, args *[]any, col, val string) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	*args = append(*args, val)
	fmt.Fprintf(b, " AND %s = $%d", col, len(*args))
}

// appendPartialEqCond emits a non-empty guard alongside the equality filter so
// PostgreSQL generic prepared plans (plan_cache_mode = force_generic_plan) can
// prove eligibility for partial indexes keyed on non-empty text columns.
func appendPartialEqCond(b *strings.Builder, args *[]any, col, val string) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	*args = append(*args, val)
	fmt.Fprintf(b, " AND %s <> '' AND %s = $%d", col, col, len(*args))
}

func nullableFloat64String(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

func nullTimePtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time.UTC()
	return &t
}

func nullBoolPtr(nb sql.NullBool) *bool {
	if !nb.Valid {
		return nil
	}
	v := nb.Bool
	return &v
}

func nullFloat64Ptr(nf sql.NullFloat64) *float64 {
	if !nf.Valid {
		return nil
	}
	v := nf.Float64
	return &v
}

func parseJSONStringSlice(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal json string slice: %w", err)
	}
	return out, nil
}

func parseJSONInt32Slice(raw []byte) ([]int32, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []int32
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal json int32 slice: %w", err)
	}
	return out, nil
}

func parseJSONStringMap(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal json string map: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
