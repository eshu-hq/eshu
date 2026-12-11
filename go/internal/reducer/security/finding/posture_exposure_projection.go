// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// PostureExposureProjector projects canonical graph exposure into
// cloud_vulnerability_posture_current for one AWS account and region
// (#12549). Declared locally so this package never imports the
// internetexposure family; internetexposure.GraphPostureExposureProjector
// satisfies it.
type PostureExposureProjector interface {
	ProjectPostureExposure(ctx context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error)
}

// projectPostureExposure reconciles exposure for every (account, region) the
// committed posture rows touch. Posture rows always carry exposure_tier "", and
// the posture upsert never rewrites exposure on conflict, so this post-commit
// pass is what lets exposure that the graph derived before the posture arrived
// reach the new rows.
func (h Handler) projectPostureExposure(ctx context.Context, scopeID, generationID string, rows []cloudposture.PostureRow) error {
	if h.PostureExposureProjector == nil {
		return nil
	}
	for _, target := range postureExposureTargets(rows) {
		res, err := h.PostureExposureProjector.ProjectPostureExposure(ctx, target[0], target[1])
		if err != nil {
			return fmt.Errorf("project exposure into cloud vulnerability postures for account %q region %q: %w", target[0], target[1], err)
		}
		slog.InfoContext(
			ctx, "cloud posture exposure projected",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("trigger", "vulnerability_posture"),
			slog.String("account_id", target[0]),
			slog.String("region", target[1]),
			slog.Int("candidates", res.Candidates),
			slog.Int("classified", res.Classified),
			slog.Int64("updated", res.Updated),
		)
	}
	return nil
}

// postureExposureTargets returns the distinct, sorted (account_id, region)
// pairs of rows, skipping rows without both.
func postureExposureTargets(rows []cloudposture.PostureRow) [][2]string {
	seen := make(map[[2]string]struct{}, 1)
	var out [][2]string
	for _, r := range rows {
		target := [2]string{strings.TrimSpace(r.AccountID), strings.TrimSpace(r.Region)}
		if target[0] == "" || target[1] == "" {
			continue
		}
		if _, dup := seen[target]; dup {
			continue
		}
		seen[target] = struct{}{}
		out = append(out, target)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}
