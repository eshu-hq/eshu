// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"fmt"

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
	// extra binds after the page limit (the delta-base generation ids).
	extra []any
	label string
}

// drain reads pages starting from the first page's bind values. next maps the
// last row of a full page to the bind values of the following page. A page
// shorter than the limit is the last one. It returns the rows and page count.
func (p pager) drain(ctx context.Context, first []any, next func(facts.Envelope) []any) ([]facts.Envelope, int, error) {
	var loaded []facts.Envelope
	args := first
	pages := 0
	for {
		page, err := p.page(ctx, args)
		if err != nil {
			return nil, pages, err
		}
		pages++
		loaded = append(loaded, page...)
		if len(page) < p.limit {
			return loaded, pages, nil
		}
		args = next(page[len(page)-1])
	}
}

func (p pager) page(ctx context.Context, args []any) ([]facts.Envelope, error) {
	bound := make([]any, 0, len(args)+2+len(p.extra))
	bound = append(bound, overlay.QueryExecMode)
	bound = append(bound, args...)
	bound = append(bound, p.limit)
	bound = append(bound, p.extra...)
	rows, err := p.queryer.QueryContext(ctx, p.query, bound...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.label, err)
	}
	defer func() { _ = rows.Close() }()
	page := make([]facts.Envelope, 0, p.limit)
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
