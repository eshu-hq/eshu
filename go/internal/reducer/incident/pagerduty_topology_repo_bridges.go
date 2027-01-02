// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// extractRepositoryBridges appends OWNED_BY_REPO and SUPPORTS_WORKLOAD for
// each input whose routing evidence reaches exact convergence. The
// repository key is the declared evidence's exact repo_id, admitted only
// through the same graph-eligibility gate as the routing evidence writer.
func extractRepositoryBridges(inputs []IncidentRoutingEvidenceInput, edges *[]map[string]any) {
	for _, input := range inputs {
		rows, _ := ExtractIncidentRoutingEvidenceRows(input)
		serviceID := strings.TrimSpace(input.Incident.ServiceID)
		if serviceID == "" {
			continue
		}
		for _, row := range rows {
			if payload.AnyToString(row["slot"]) != incidentRoutingSlotIntended {
				continue
			}
			repoID := strings.TrimSpace(payload.AnyToString(row["repo_id"]))
			if repoID == "" {
				continue
			}
			sourceUID := pagerdutyNodeUID(topologyLabelPagerDutyService, input.Incident.Provider, serviceID)
			*edges = append(*edges, map[string]any{
				"relationship_type": "OWNED_BY_REPO",
				"source_label":      topologyLabelPagerDutyService,
				"target_label":      "Repository",
				"source_uid":        sourceUID,
				"target_key":        repoID,
				"resolution_method": "exact_declared_applied_observed_convergence",
			})
			if name := strings.TrimSpace(input.Incident.ServiceName); name != "" {
				*edges = append(*edges, map[string]any{
					"relationship_type": "SUPPORTS_WORKLOAD",
					"source_label":      topologyLabelPagerDutyService,
					"target_label":      "Workload",
					"source_uid":        sourceUID,
					"target_key":        name,
					"repo_id":           repoID,
					"resolution_method": "exact_workload_name_in_owning_repository",
				})
			}
		}
	}
}
