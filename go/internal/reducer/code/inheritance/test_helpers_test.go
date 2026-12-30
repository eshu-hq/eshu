// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inheritance

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// This package moved out of the flat internal/reducer root under issue #6061,
// and Go test files cannot share unexported symbols across a package boundary.
// stubFactLoader, rowUsesRefreshFence and isRepoRefreshRow below are therefore
// local copies of reducer-root test/production helpers, not new behavior.

// stubFactLoader returns a fixed envelope set for every scope generation.
type stubFactLoader struct {
	envelopes []facts.Envelope
	calls     int
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

// rowUsesRefreshFence reports whether a per-edge row carries the marker that
// lets the worker fence it behind its paired repo refresh intent.
func rowUsesRefreshFence(row model.Row) bool {
	return payload.PayloadBool(row.Payload, model.RetractViaRefreshKey)
}

// isRepoRefreshRow reports whether a row is a per-repo refresh intent -- the one
// row that owns the domain's single retract. It reads the same payload key and
// constant the reducer root's fence does.
func isRepoRefreshRow(row model.Row) bool {
	return payload.PayloadStr(row.Payload, "intent_type") == model.RepoRefreshIntentType
}

// recordingInheritanceIntentWriter captures the durable shared-projection intents
// the promoted MaterializationHandler emits, so handler tests assert
// on emitted intents instead of direct edge writes (#2867).
type recordingInheritanceIntentWriter struct {
	rows []model.Row
}

func (w *recordingInheritanceIntentWriter) UpsertIntents(_ context.Context, rows []model.Row) error {
	w.rows = append(w.rows, rows...)
	return nil
}

// refreshRows returns the per-repo refresh intents (the rows that own the
// retract) the writer captured.
func (w *recordingInheritanceIntentWriter) refreshRows() []model.Row {
	var out []model.Row
	for _, row := range w.rows {
		if isRepoRefreshRow(row) {
			out = append(out, row)
		}
	}
	return out
}

// edgeRows returns the write-only per-edge intents the writer captured.
func (w *recordingInheritanceIntentWriter) edgeRows() []model.Row {
	var out []model.Row
	for _, row := range w.rows {
		if !isRepoRefreshRow(row) {
			out = append(out, row)
		}
	}
	return out
}
