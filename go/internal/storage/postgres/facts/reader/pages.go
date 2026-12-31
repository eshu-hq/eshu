// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// pager drains one keyset statement page by page.
type pager struct {
	queryer db.Queryer
	query   string
	limit   int
	// maxRows bounds how many rows this drain call may load before failing
	// closed; totalLimit is the caller's Env.MaxRows reported in the error.
	maxRows    int
	totalLimit int
	// extra binds after the page limit (the delta-base generation ids).
	extra []any
	label string
}

// drain reads pages starting from the first page's bind values. next maps the
// last row of a full page to the bind values of the following page. A page
// shorter than the requested limit is the last one. Reading more than
// p.maxRows fails closed with *RowLimitExceededError.
func (p pager) drain(ctx context.Context, first []any, next func(facts.Envelope) []any) ([]facts.Envelope, int, error) {
	var loaded []facts.Envelope
	args := first
	pages := 0
	for {
		remaining := p.maxRows - len(loaded)
		pageLimit := min(p.limit, remaining+1)
		page, err := p.page(ctx, args, pageLimit)
		if err != nil {
			return nil, pages, err
		}
		pages++
		if len(page) > remaining {
			return nil, pages, &RowLimitExceededError{Read: p.label, Limit: p.totalLimit}
		}
		loaded = append(loaded, page...)
		if len(page) < pageLimit {
			return loaded, pages, nil
		}
		args = next(page[len(page)-1])
	}
}

func (p pager) page(ctx context.Context, args []any, limit int) ([]facts.Envelope, error) {
	bound := slices.Concat([]any{overlay.QueryExecMode}, args, []any{limit}, p.extra)
	rows, err := p.queryer.QueryContext(ctx, p.query, bound...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.label, err)
	}
	defer func() { _ = rows.Close() }()
	page := make([]facts.Envelope, 0, limit)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", p.label, scanErr)
		}
		page = append(page, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", p.label, err)
	}
	return page, nil
}
