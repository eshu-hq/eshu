// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

// NVDBaselineControlStore returns the durable NVD baseline operator controls
// store over the admin writer database so POST /api/v0/admin/nvd-baseline/pause,
// POST /api/v0/admin/nvd-baseline/resume, and GET /api/v0/admin/nvd-baseline/status
// operate on vulnerability_nvd_baseline_controls (#10829).
func (s *postgresStore) NVDBaselineControlStore() admin.NVDBaselineControlStore {
	if s.database == nil {
		return nil
	}
	return nvdBaselineControlAdapter{
		store: vulnerabilitystore.NewNVDBaselineControlStore(s.database),
	}
}

type nvdBaselineControlAdapter struct {
	store vulnerabilitystore.NVDBaselineControlStore
}

func (a nvdBaselineControlAdapter) ReadNVDBaselineControl(
	ctx context.Context,
	baselineRunID string,
) (admin.NVDBaselineControlRow, bool, error) {
	row, found, err := a.store.ReadNVDBaselineControl(ctx, baselineRunID)
	if err != nil || !found {
		return admin.NVDBaselineControlRow{}, found, err
	}
	return mapNVDBaselineControlRow(row), true, nil
}

func (a nvdBaselineControlAdapter) PauseNVDBaseline(
	ctx context.Context,
	baselineRunID, reason, actor string,
) (admin.NVDBaselineControlRow, bool, error) {
	row, changed, err := a.store.PauseNVDBaseline(ctx, baselineRunID, reason, actor)
	if err != nil {
		return admin.NVDBaselineControlRow{}, false, err
	}
	return mapNVDBaselineControlRow(row), changed, nil
}

func (a nvdBaselineControlAdapter) ResumeNVDBaseline(
	ctx context.Context,
	baselineRunID, reason, actor string,
) (admin.NVDBaselineControlRow, bool, error) {
	row, changed, err := a.store.ResumeNVDBaseline(ctx, baselineRunID, reason, actor)
	if err != nil {
		return admin.NVDBaselineControlRow{}, false, err
	}
	return mapNVDBaselineControlRow(row), changed, nil
}

func mapNVDBaselineControlRow(row vulnerabilitystore.NVDBaselineControlRow) admin.NVDBaselineControlRow {
	return admin.NVDBaselineControlRow{
		BaselineRunID: row.BaselineRunID,
		Paused:        row.Paused,
		PausedAt:      row.PausedAt,
		ResumedAt:     row.ResumedAt,
		Reason:        row.Reason,
		Actor:         row.Actor,
		Revision:      row.Revision,
		UpdatedAt:     row.UpdatedAt,
	}
}
