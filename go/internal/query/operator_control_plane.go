// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

// operatorControlPlaneStatusReadFailedMessage is the fixed body of a failed
// status snapshot read on GET /api/v0/status/operator-control-plane (#7674).
// The reader error can quote SQL, relation names, and hosts, so it goes on the
// request span, never into the body. The snapshot reads through the guarded
// PostgreSQL reader, so a stale or timed-out reader answers the retryable 503
// under operatorControlPlaneStatusCapability, which the error envelope names
// (#8227).
const operatorControlPlaneStatusReadFailedMessage = "operator control plane status read failed"

// operatorControlPlaneStatusCapability is the capability-matrix key a
// reader-fence 503 on GET /api/v0/status/operator-control-plane names in
// error.capability.
const operatorControlPlaneStatusCapability = "operations.operator_control_plane_status"

// read model projects. It is set above the bounded reducer-domain catalog
// (~52 domains) so a dead-lettered domain with low outstanding work is never
// dropped by the default top-N backlog cap; surfacing every dead letter is the
// point of this read model.
const operatorControlPlaneDomainLimit = 256

// getOperatorControlPlane returns the unified operator read model: queue
// pressure with claim-latency and stuck-work signals, reducer-domain backlogs,
// collector-family promotion verdicts with the newest proof artifact, and
// dead-letter state classed by reducer domain and collector-generation commit.
// It loads exactly one status snapshot (the /api/v0/status/pipeline read path
// without the Terraform-state and registry reads it never renders) and
// projects it in memory, adding no database cost.
//
// Scoped tokens receive the same aggregate counts with raw correlation IDs and
// instance-scoped labels redacted; shared tokens see the full read model.
func (h *StatusHandler) getOperatorControlPlane(w http.ResponseWriter, r *http.Request) {
	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}

	opts := status.DefaultOptions()
	opts.DomainLimit = operatorControlPlaneDomainLimit
	_, report, err := loadStatusReportFiltered(r.Context(), h.StatusReader, time.Now(), opts, operatorStatusSelection())
	if err != nil {
		if WriteGraphReadError(w, r, err, operatorControlPlaneStatusCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, operatorControlPlaneStatusReadFailedMessage)
		return
	}

	cp := status.ControlPlane(report)
	WriteJSON(w, http.StatusOK, withActiveWorkSource(operatorControlPlaneToMap(cp, scopedAuthContext(r.Context())), report.ActiveWorkSource))
}

// operatorControlPlaneToMap renders the read model to a JSON-friendly map. When
// scoped is true, raw work-item/scope/generation identifiers and instance-level
// labels are withheld while every aggregate count and age is preserved.
func operatorControlPlaneToMap(cp status.OperatorControlPlane, scoped bool) map[string]any {
	result := map[string]any{
		"version":            buildinfo.AppVersion(),
		"as_of":              cp.AsOf.Format(time.RFC3339),
		"scoped":             scoped,
		"health":             healthToMap(cp.Health),
		"queue":              operatorQueueToMap(cp.Queue),
		"reducer_domains":    operatorReducerDomainsToSlice(cp.ReducerDomains),
		"collector_families": operatorCollectorFamiliesToSlice(cp.CollectorFamilies, scoped),
		"dead_letters":       operatorDeadLettersToMap(cp.DeadLetters, scoped),
		"retry_policies":     retryPoliciesToSlice(cp.RetryPolicies),
	}
	if cp.CollectorFamiliesTruncated {
		result["collector_families_truncated"] = true
	}
	return result
}

func operatorQueueToMap(q status.OperatorQueueView) map[string]any {
	return map[string]any{
		"total":       q.Total,
		"outstanding": q.Outstanding,
		"pending":     q.Pending,
		"in_flight":   q.InFlight,
		"retrying":    q.Retrying,
		"dead_letter": q.DeadLetter,
		"claim_latency": map[string]any{
			"overdue_claims":             q.OverdueClaims,
			"oldest_outstanding_age":     q.OldestOutstandingAge.Seconds(),
			"oldest_outstanding_age_ms":  q.OldestOutstandingAge.Milliseconds(),
			"coordinator_oldest_pending": q.OldestPendingAge.Seconds(),
		},
		"stuck": map[string]any{
			"oldest_outstanding_age": q.OldestOutstandingAge.Seconds(),
			"blocked_conflicts":      q.BlockedConflicts,
		},
	}
}

func operatorReducerDomainsToSlice(domains []status.DomainBacklog) []map[string]any {
	result := make([]map[string]any, 0, len(domains))
	for _, d := range domains {
		result = append(result, map[string]any{
			"domain":      d.Domain,
			"outstanding": d.Outstanding,
			"in_flight":   d.InFlight,
			"retrying":    d.Retrying,
			"dead_letter": d.DeadLetter,
			"failed":      d.Failed,
			"oldest_age":  d.OldestAge.Seconds(),
		})
	}
	return result
}

// operatorRetiredInstanceLimit caps retired_disabled_instances on each
// collector family. The list grows with disabled or deactivated siblings, so it
// is bounded in instance_id order; retired_disabled_count keeps the full total
// and retired_disabled_instances_truncated reports the cut.
const operatorRetiredInstanceLimit = 64

func operatorCollectorFamiliesToSlice(families []status.OperatorCollectorFamily, scoped bool) []map[string]any {
	result := make([]map[string]any, 0, len(families))
	for _, fam := range families {
		row := map[string]any{
			"collector_kind":   fam.CollectorKind,
			"promotion_state":  fam.PromotionState,
			"health":           fam.Health,
			"claim_state":      fam.ClaimState,
			"reducer_readback": fam.ReducerReadback,
			"last_observed_at": nullableRFC3339(fam.LastObservedAt),
			"telemetry":        fam.TelemetryHandles,
		}
		if len(fam.RetiredDisabledInstances) > 0 {
			row["retired_disabled_count"] = len(fam.RetiredDisabledInstances)
		}
		// Family display names, blockers, and retired instance identifiers can
		// echo instance-specific labels; withhold them from scoped callers while
		// keeping the verdict and aggregate retired count.
		if !scoped {
			row["display_name"] = fam.DisplayName
			row["blockers"] = fam.Blockers
			if len(fam.RetiredDisabledInstances) > 0 {
				retired := slices.Clone(fam.RetiredDisabledInstances)
				slices.SortStableFunc(retired, func(a, b collector.RetiredInstance) int {
					return strings.Compare(a.InstanceID, b.InstanceID)
				})
				if len(retired) > operatorRetiredInstanceLimit {
					retired = retired[:operatorRetiredInstanceLimit]
					row["retired_disabled_instances_truncated"] = true
				}
				row["retired_disabled_instances"] = retiredInstancesToSlice(retired)
			}
		}
		result = append(result, row)
	}
	return result
}

func retiredInstancesToSlice(rows []collector.RetiredInstance) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := map[string]any{
			"instance_id": row.InstanceID,
		}
		if !row.DeactivatedAt.IsZero() {
			item["deactivated_at"] = row.DeactivatedAt.UTC().Format(time.RFC3339)
		}
		if !row.LastObservedAt.IsZero() {
			item["last_observed_at"] = row.LastObservedAt.UTC().Format(time.RFC3339)
		}
		if !row.UpdatedAt.IsZero() {
			item["updated_at"] = row.UpdatedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out
}

func operatorDeadLettersToMap(dead status.OperatorDeadLetters, scoped bool) map[string]any {
	byDomain := make([]map[string]any, 0, len(dead.ByDomain))
	for _, d := range dead.ByDomain {
		byDomain = append(byDomain, map[string]any{
			"domain":      d.Domain,
			"dead_letter": d.DeadLetter,
			"oldest_age":  d.OldestAge.Seconds(),
		})
	}

	// Emit latest_failure only when a failure exists so consumers do not read an
	// all-empty object as a failure record.
	var latest any
	if dead.LatestFailureClass != "" || !dead.LatestFailureAt.IsZero() {
		fields := map[string]any{
			"failure_class": dead.LatestFailureClass,
			"domain":        dead.LatestFailureDomain,
			"at":            nullableRFC3339(dead.LatestFailureAt),
		}
		// Raw queue/scope/generation identifiers correlate to internal rows and
		// are withheld from scoped callers; the class and domain stay visible.
		if !scoped {
			fields["work_item_id"] = dead.LatestFailureWorkItemID
			fields["scope_id"] = dead.LatestFailureScopeID
			fields["generation_id"] = dead.LatestFailureGenerationID
		}
		latest = fields
	}

	return map[string]any{
		"queue_dead_letter":    dead.QueueDeadLetter,
		"by_domain":            byDomain,
		"collector_generation": collectorGenerationDeadLettersToMap(dead.CollectorGeneration),
		"latest_failure":       latest,
	}
}
