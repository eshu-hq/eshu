// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

const maxNVDBaselineControlFieldLength = 512

// NVDBaselineControlInput carries operator inputs for pausing or resuming an
// NVD historical baseline loader run (eshu-hq/eshu#10829). All three fields
// are mandatory so the single-writer controls row, governance audit trail, and
// structured logs always record which run changed, why, and by whom.
type NVDBaselineControlInput struct {
	BaselineRunID string
	Reason        string
	Actor         string
}

// PauseNVDBaseline validates CLI flags and invokes
// POST /api/v0/admin/nvd-baseline/pause.
func PauseNVDBaseline(client Client, in NVDBaselineControlInput) (any, error) {
	return mutateNVDBaselineControl(client, "/api/v0/admin/nvd-baseline/pause", in)
}

// ResumeNVDBaseline validates CLI flags and invokes
// POST /api/v0/admin/nvd-baseline/resume.
func ResumeNVDBaseline(client Client, in NVDBaselineControlInput) (any, error) {
	return mutateNVDBaselineControl(client, "/api/v0/admin/nvd-baseline/resume", in)
}

func mutateNVDBaselineControl(client Client, path string, in NVDBaselineControlInput) (any, error) {
	runID := strings.TrimSpace(in.BaselineRunID)
	reason := strings.TrimSpace(in.Reason)
	actor := strings.TrimSpace(in.Actor)
	if runID == "" {
		return nil, fmt.Errorf("--run-id is required")
	}
	if utf8.RuneCountInString(runID) > maxNVDBaselineControlFieldLength {
		return nil, fmt.Errorf("--run-id must be at most %d characters", maxNVDBaselineControlFieldLength)
	}
	if reason == "" {
		return nil, fmt.Errorf("--reason is required")
	}
	if utf8.RuneCountInString(reason) > maxNVDBaselineControlFieldLength {
		return nil, fmt.Errorf("--reason must be at most %d characters", maxNVDBaselineControlFieldLength)
	}
	if actor == "" {
		return nil, fmt.Errorf("--actor is required")
	}
	if utf8.RuneCountInString(actor) > maxNVDBaselineControlFieldLength {
		return nil, fmt.Errorf("--actor must be at most %d characters", maxNVDBaselineControlFieldLength)
	}
	body := map[string]any{
		"baseline_run_id": runID,
		"reason":          reason,
		"actor":           actor,
	}
	var result any
	if err := client.Post(path, body, &result); err != nil {
		return nil, err //nolint:wrapcheck // Client error is already operator-facing (#10829).
	}
	return result, nil
}

// NVDBaselineStatus validates CLI flags and invokes
// GET /api/v0/admin/nvd-baseline/status?baseline_run_id=<id>.
func NVDBaselineStatus(client Client, baselineRunID string) (any, error) {
	runID := strings.TrimSpace(baselineRunID)
	if runID == "" {
		return nil, fmt.Errorf("--run-id is required")
	}
	if utf8.RuneCountInString(runID) > maxNVDBaselineControlFieldLength {
		return nil, fmt.Errorf("--run-id must be at most %d characters", maxNVDBaselineControlFieldLength)
	}
	var result any
	path := "/api/v0/admin/nvd-baseline/status?baseline_run_id=" + url.QueryEscape(runID)
	if err := client.Get(path, &result); err != nil {
		return nil, err //nolint:wrapcheck // Client error is already operator-facing (#10829).
	}
	return result, nil
}
