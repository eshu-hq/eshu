// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"context"
	"fmt"
	"strings"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// PythonReachabilityEnv supplies the database handle, optional LSN-fenced
// standby reader, and static-snapshot flag for FoldPythonReachabilityFiles.
type PythonReachabilityEnv struct {
	DB             db.ExecQueryer
	LSN            db.LSNFencedReader
	StaticSnapshot bool
}

// FoldPythonReachabilityFiles pages one scope generation's file facts filtered
// by a top-level payload key/value allowlist and folds each row into fold,
// dropping the decoded envelope, returning the folded file count and the raw
// payload bytes read. Live memory stays bounded by the index plus one page
// instead of every decoded payload (#9860). It mirrors the page loop of
// ListFactsByKindAndPayloadValue, including the snapshot variants, so the
// engaged and disengaged loops read the same rows.
func FoldPythonReachabilityFiles(
	ctx context.Context,
	env PythonReachabilityEnv,
	scopeID string,
	generationID string,
	payloadKey string,
	payloadValues []string,
	fold contractsupply.FileFoldSnapshot,
) (int, int64, error) {
	if env.DB == nil {
		return 0, 0, fmt.Errorf("fact store database is required")
	}
	payloadKey = strings.TrimSpace(payloadKey)
	payloadValues = filters.CleanFactKinds(payloadValues)
	if payloadKey == "" || len(payloadValues) == 0 || fold == nil {
		return 0, 0, nil
	}

	var files int
	var payloadBytes int64
	var lsnReader db.LSNFencedReader
	if !env.StaticSnapshot {
		lsnReader = env.LSN
	}
	// One read-only repeatable-read snapshot covers every page, so the pages
	// see one state even as concurrent writers advance the generation.
	resolveLSN := func(lsnCtx context.Context) (string, error) {
		return pgshared.ResolveScopeGenerationCommittedLSN(lsnCtx, env.DB, scopeID, generationID)
	}
	err := pgshared.WithLSNFencedOrRepeatableRead(ctx, env.DB, lsnReader, resolveLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
		var attemptFiles int
		var attemptBytes int64
		var cursorObservedAt *time.Time
		var cursorFactID string
		attemptFold := fold
		if lsnReader != nil {
			attemptFold = fold.Clone()
		}
		for {
			page, err := foldPythonReachabilityFilePage(attemptCtx, queryer, env.StaticSnapshot, scopeID, generationID, payloadKey, payloadValues, cursorObservedAt, cursorFactID, attemptFold)
			if err != nil {
				return err
			}
			attemptFiles += page.files
			attemptBytes += page.payloadBytes
			if page.rows < pgshared.ListFactsByKindPageSize {
				if attemptFold != fold {
					fold.ReplaceFrom(attemptFold)
				}
				files, payloadBytes = attemptFiles, attemptBytes
				return nil
			}
			cursorObservedAt, cursorFactID = page.lastObservedAt, page.lastFactID
		}
	})
	if err != nil {
		return 0, 0, err
	}
	return files, payloadBytes, nil
}

type pythonReachabilityFilePage struct {
	rows           int
	files          int
	payloadBytes   int64
	lastObservedAt *time.Time
	lastFactID     string
}

// foldPythonReachabilityFilePage reads one stable-order page of file facts
// and folds each row, so no page of decoded file payloads is ever held.
func foldPythonReachabilityFilePage(
	ctx context.Context,
	queryer db.Queryer,
	staticSnapshot bool,
	scopeID string,
	generationID string,
	payloadKey string,
	payloadValues []string,
	cursorObservedAt *time.Time,
	cursorFactID string,
	fold contractsupply.FileFoldSnapshot,
) (pythonReachabilityFilePage, error) {
	query := pgshared.ListFactsByKindAndPayloadValueQuery
	if staticSnapshot {
		query = pgshared.ProtectedStaticFactsByPayloadQuery
	}
	args := []any{
		scopeID,
		generationID,
		factload.FactKindFile,
		payloadKey,
		payloadValues,
		pgshared.ListFactsByKindPageSize,
	}
	if cursorObservedAt != nil {
		query = pgshared.ListFactsByKindAndPayloadValueCursorQuery
		if staticSnapshot {
			query = pgshared.ProtectedStaticFactsByPayloadCursorQuery
		}
		args = []any{
			scopeID,
			generationID,
			factload.FactKindFile,
			payloadKey,
			payloadValues,
			cursorObservedAt.UTC(),
			cursorFactID,
			pgshared.ListFactsByKindPageSize,
		}
	}

	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return pythonReachabilityFilePage{}, fmt.Errorf("fold python reachability files: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var page pythonReachabilityFilePage
	for rows.Next() {
		// The row shape has one home in backfill: same SELECT list, plus the
		// raw payload byte size for the operator signals. The payload decodes
		// through the typed file-payload decode (#9861), carrying only the
		// keys the reachability readers consume; the size stays raw bytes.
		envelope, size, scanErr := backfill.ScanTypedFileEnvelopeWithPayloadSize(rows)
		if scanErr != nil {
			return pythonReachabilityFilePage{}, fmt.Errorf("fold python reachability files: %w", scanErr)
		}
		observedAt := envelope.ObservedAt.UTC()
		page.lastObservedAt = &observedAt
		page.lastFactID = envelope.FactID
		page.rows++
		page.payloadBytes += int64(size)
		folded, foldErr := facts.FoldAdd(fold, envelope)
		if foldErr != nil {
			return pythonReachabilityFilePage{}, foldErr
		}
		if folded {
			page.files++
		}
	}
	if err := rows.Err(); err != nil {
		return pythonReachabilityFilePage{}, fmt.Errorf("fold python reachability files: %w", err)
	}
	return page, nil
}
