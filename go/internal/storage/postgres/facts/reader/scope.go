// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// ListFactsByKind implements FactReader. Outside WithSnapshot the pages are
// read directly; the same-scope read has no delta fold, so a snapshot only
// pins the view when the caller shares one.
func (r *Reader) ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	kinds := cleanKinds(factKinds)
	if len(kinds) == 0 {
		return nil, nil
	}
	if r.env.DB == nil {
		return nil, fmt.Errorf("fact reader database is required")
	}
	var loaded []facts.Envelope
	for _, kind := range kinds {
		p := pager{
			queryer:    r.env.DB,
			query:      scopeQuery(kind),
			limit:      r.env.PageSize,
			maxRows:    r.env.MaxRows - len(loaded),
			totalLimit: r.env.MaxRows,
			label:      "list facts by kind",
		}
		rows, _, err := p.drain(ctx,
			[]any{kind, scopeID, generationID, emptyCursor.observedAt, emptyCursor.factID},
			func(last facts.Envelope) []any {
				return []any{kind, scopeID, generationID, last.ObservedAt.UTC(), last.FactID}
			})
		if err != nil {
			return nil, r.recordRowLimitExceeded(ctx, err)
		}
		loaded = append(loaded, rows...)
	}
	return loaded, nil
}
