// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

// OperatorControlPlane is the unified operator read model for the control-plane
// epic: one projection that answers what is broken, stale, blocked, or safe to
// replay across the queue, reducer domains, collector families, and dead-letter
// state. It is a pure projection of an already-loaded Report and performs no
// I/O, so it adds no database or graph cost beyond the snapshot the caller has
// already loaded.
type OperatorControlPlane struct {
	// AsOf is the snapshot time inherited from the projected Report.
	AsOf time.Time
	// Health is the operator-facing health verdict and reasons.
	Health HealthSummary
	// Queue carries depth, claim-latency, stuck-work, and retry pressure.
	Queue OperatorQueueView
	// ReducerDomains lists reducer/projection domain backlogs, highest pressure
	// first, each retaining retry and dead-letter detail for drilldown.
	ReducerDomains []DomainBacklog
	// CollectorFamilies lists one promotion verdict per collector family with
	// the newest proof-artifact timestamps for correlation.
	CollectorFamilies []OperatorCollectorFamily
	// CollectorFamiliesTruncated is true when runtime collector kinds missing
	// from the catalog exceeded MaxOperatorDriftCollectorFamilies and the tail
	// was dropped. Catalog families are never dropped.
	CollectorFamiliesTruncated bool
	// DeadLetters captures dead-letter pressure across the queue and the
	// collector-generation commit path, keyed by operator-facing class.
	DeadLetters OperatorDeadLetters
	// RetryPolicies is the active per-stage retry policy summary.
	RetryPolicies []RetryPolicySummary
}

// OperatorQueueView captures queue depth, claim-latency, stuck-work, and retry
// signals already computed on the Report's queue snapshot and coordinator.
type OperatorQueueView struct {
	// Total is every tracked work item regardless of status.
	Total int
	// Outstanding is pending+claimed+running+retrying work.
	Outstanding int
	// Pending is unclaimed work.
	Pending int
	// InFlight is claimed or running work.
	InFlight int
	// Retrying is work scheduled for another attempt.
	Retrying int
	// DeadLetter is terminal queue work awaiting operator action.
	DeadLetter int
	// OverdueClaims counts claims whose lease deadline has passed; a primary
	// claim-latency signal.
	OverdueClaims int
	// OldestOutstandingAge is the age of the oldest outstanding item; the
	// primary stuck-work signal.
	OldestOutstandingAge time.Duration
	// OldestPendingAge is the coordinator's oldest pending claim age, a
	// secondary claim-latency signal. Zero when no coordinator snapshot exists.
	OldestPendingAge time.Duration
	// BlockedConflicts counts distinct conflict-domain blockages holding work.
	BlockedConflicts int
}

// OperatorCollectorFamily is one collector family's promotion verdict, health,
// and newest proof-artifact timestamps, derived from the promotion-proof spine.
type OperatorCollectorFamily struct {
	// CollectorKind is the durable collector family identifier.
	CollectorKind string
	// DisplayName is the operator-facing family label.
	DisplayName string
	// PromotionState is the derived promotion verdict (implemented, gated, ...).
	PromotionState string
	// Health is the underlying runtime health, empty when no instance exists.
	Health string
	// ClaimState describes how the family executes (claim_driven, direct, ...).
	ClaimState string
	// ReducerReadback reports whether reducer-projected evidence is available.
	ReducerReadback string
	// LastObservedAt is the newest proof-artifact observation timestamp.
	LastObservedAt time.Time
	// TelemetryHandles lists stable metric and span names for diagnosis.
	TelemetryHandles []string
	// Blockers are safe, human-readable reasons the family is not implemented.
	Blockers []string
	// RetiredDisabledInstances lists disabled or deactivated sibling instances
	// coexisting with active instances of this family (#12218). Non-blocking
	// historical metadata; empty when none exist or when the family is disabled.
	RetiredDisabledInstances []collector.RetiredInstance
}

// OperatorDeadLetters captures dead-letter pressure for the read model. Queue
// dead letters are classed by reducer domain; collector-generation commit
// failures are summarized separately; the newest queue failure carries safe
// correlation IDs.
type OperatorDeadLetters struct {
	// QueueDeadLetter is the total dead-lettered queue work.
	QueueDeadLetter int
	// ByDomain lists reducer-domain dead-letter classes, highest count first.
	// Domains with zero dead letters are excluded.
	ByDomain []DomainDeadLetter
	// CollectorGeneration summarizes pre-queue collector commit dead letters.
	CollectorGeneration collector.GenerationDeadLetterSnapshot
	// LatestFailureClass is the newest queue failure class, empty when none.
	LatestFailureClass string
	// LatestFailureDomain is the newest queue failure domain.
	LatestFailureDomain string
	// LatestFailureWorkItemID correlates the newest failure to queue rows.
	LatestFailureWorkItemID string
	// LatestFailureScopeID correlates the newest failure to a scope.
	LatestFailureScopeID string
	// LatestFailureGenerationID correlates the newest failure to a generation.
	LatestFailureGenerationID string
	// LatestFailureAt is the newest failure update time, zero when none.
	LatestFailureAt time.Time
}

// DomainDeadLetter is one reducer-domain dead-letter class and its age.
type DomainDeadLetter struct {
	// Domain is the reducer/projection domain name.
	Domain string
	// DeadLetter is the dead-letter count in this domain.
	DeadLetter int
	// OldestAge is the age of the oldest backlog item in this domain.
	OldestAge time.Duration
}

// ControlPlane projects an already-loaded Report into the unified operator read
// model. It performs no I/O. Collector families are enumerated from the
// promotion-proof spine so every known family yields at least one verdict.
func ControlPlane(report Report) OperatorControlPlane {
	families, familiesTruncated := controlPlaneCollectorFamilies(report)
	return OperatorControlPlane{
		AsOf:                       report.AsOf,
		Health:                     report.Health,
		Queue:                      controlPlaneQueue(report),
		ReducerDomains:             controlPlaneReducerDomains(report.DomainBacklogs),
		CollectorFamilies:          families,
		CollectorFamiliesTruncated: familiesTruncated,
		DeadLetters:                controlPlaneDeadLetters(report),
		// Clone so the read model never aliases the caller's slice; every other
		// projected slice is likewise freshly built.
		RetryPolicies: cloneRetryPolicies(report.RetryPolicies),
	}
}

// controlPlaneReducerDomains returns a copy of the domain backlogs sorted by
// operator pressure (highest outstanding, then oldest age, then name) so the
// read model is self-contained regardless of how the caller built the Report.
func controlPlaneReducerDomains(rows []DomainBacklog) []DomainBacklog {
	if len(rows) == 0 {
		return nil
	}
	sorted := make([]DomainBacklog, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Outstanding != sorted[j].Outstanding {
			return sorted[i].Outstanding > sorted[j].Outstanding
		}
		if sorted[i].OldestAge != sorted[j].OldestAge {
			return sorted[i].OldestAge > sorted[j].OldestAge
		}
		return sorted[i].Domain < sorted[j].Domain
	})
	return sorted
}

func controlPlaneQueue(report Report) OperatorQueueView {
	view := OperatorQueueView{
		Total:                report.Queue.Total,
		Outstanding:          report.Queue.Outstanding,
		Pending:              report.Queue.Pending,
		InFlight:             report.Queue.InFlight,
		Retrying:             report.Queue.Retrying,
		DeadLetter:           report.Queue.DeadLetter,
		OverdueClaims:        report.Queue.OverdueClaims,
		OldestOutstandingAge: report.Queue.OldestOutstandingAge,
		BlockedConflicts:     len(report.QueueBlockages),
	}
	if report.Coordinator != nil {
		view.OldestPendingAge = report.Coordinator.OldestPendingAge
	}
	return view
}

// MaxOperatorDriftCollectorFamilies caps the collector families the operator
// control plane lists for runtime collector kinds the readiness catalog does not
// declare (catalog drift). Every catalog family is always listed; only the drift
// tail is bounded, in collector_kind order, and CollectorFamiliesTruncated
// reports the cut so an operator knows to reconcile the catalog.
const MaxOperatorDriftCollectorFamilies = 64

func controlPlaneCollectorFamilies(report Report) ([]OperatorCollectorFamily, bool) {
	// A nil catalog enumerates the full collector fleet so every known family
	// yields a verdict, including absent and unsupported families an operator
	// must still see in the read model.
	proofs := collector.PromotionProofs(report.CollectorEvidence(), collector.PromotionOptions{
		AsOf:       report.AsOf,
		StaleAfter: collector.DefaultPromotionStaleAfter,
	})
	return boundDriftCollectorFamilies(rollupOperatorCollectorFamilies(proofs))
}

// boundDriftCollectorFamilies keeps every catalog family and at most
// MaxOperatorDriftCollectorFamilies of the rest. The input is already sorted by
// collector kind, so the kept drift rows are the first ones in that order.
func boundDriftCollectorFamilies(families []OperatorCollectorFamily) ([]OperatorCollectorFamily, bool) {
	cataloged := map[string]bool{}
	for _, entry := range collector.DefaultCatalog() {
		cataloged[entry.CollectorKind] = true
	}
	kept := make([]OperatorCollectorFamily, 0, len(families))
	drift := 0
	truncated := false
	for _, family := range families {
		if !cataloged[family.CollectorKind] {
			if drift >= MaxOperatorDriftCollectorFamilies {
				truncated = true
				continue
			}
			drift++
		}
		kept = append(kept, family)
	}
	return kept, truncated
}

// rollupOperatorCollectorFamilies collapses instance-level promotion proofs to
// one verdict per collector family via collector.RollupFamilyProofs, evaluating
// active instances as authoritative and carrying retired disabled siblings as
// non-blocking historical metadata (#12218).
func rollupOperatorCollectorFamilies(proofs []collector.PromotionProof) []OperatorCollectorFamily {
	rolled := collector.RollupFamilyProofs(proofs)
	families := make([]OperatorCollectorFamily, 0, len(rolled))
	for _, fam := range rolled {
		families = append(families, OperatorCollectorFamily{
			CollectorKind:            fam.CollectorKind,
			DisplayName:              fam.DisplayName,
			PromotionState:           fam.PromotionState,
			Health:                   fam.Health,
			ClaimState:               fam.ClaimState,
			ReducerReadback:          fam.ReducerReadback,
			LastObservedAt:           fam.LastObservedAt,
			TelemetryHandles:         fam.TelemetryHandles,
			Blockers:                 fam.Blockers,
			RetiredDisabledInstances: fam.RetiredDisabledInstances,
		})
	}
	return families
}

func controlPlaneDeadLetters(report Report) OperatorDeadLetters {
	dead := OperatorDeadLetters{
		QueueDeadLetter:     report.Queue.DeadLetter,
		CollectorGeneration: report.CollectorGenerationDeadLetters,
	}

	for _, domain := range report.DomainBacklogs {
		if domain.DeadLetter <= 0 {
			continue
		}
		dead.ByDomain = append(dead.ByDomain, DomainDeadLetter{
			Domain:     domain.Domain,
			DeadLetter: domain.DeadLetter,
			OldestAge:  domain.OldestAge,
		})
	}
	sort.Slice(dead.ByDomain, func(i, j int) bool {
		if dead.ByDomain[i].DeadLetter != dead.ByDomain[j].DeadLetter {
			return dead.ByDomain[i].DeadLetter > dead.ByDomain[j].DeadLetter
		}
		return dead.ByDomain[i].Domain < dead.ByDomain[j].Domain
	})

	if failure := report.LatestQueueFailure; failure != nil {
		dead.LatestFailureClass = failure.FailureClass
		dead.LatestFailureDomain = failure.Domain
		dead.LatestFailureWorkItemID = failure.WorkItemID
		dead.LatestFailureScopeID = failure.ScopeID
		dead.LatestFailureGenerationID = failure.GenerationID
		dead.LatestFailureAt = failure.UpdatedAt
	}

	return dead
}
