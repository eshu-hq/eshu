// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/freshness"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
)

// readTableProbes drives capabilities that answer from one named Postgres table
// rather than from fact_records: the operator inspection reads, the admission
// decision read model, the container image identity read models, the governance
// audit reads, and the freshness generation lifecycle.
//
// freshness.changed_since and freshness.service_changed_since are multi-statement
// chains (scope or lineage lookup, prior generation, counts, samples); their
// handler probes walk them with canned rows (probes_handler_l4_freshness_test.go).
// The kind canary accepts the legacy diff's bare-column exclusion through
// kindBareColumnPins (TestChangedSinceCanaryPinIsExercisedAndGoesStale).
func readTableProbes() []probe {
	operator := func(run func(context.Context, admin.ReadStore)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) { run(ctx, adminstore.NewReadStore(recorder)) }
	}
	granted := func(ids ...string) []string { return ids }
	// The list route reads the evidence table only when include_evidence is set.
	admission := func(filter evidence.AdmissionDecisionReadFilter, includeEvidence bool) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := query.NewPostgresAdmissionDecisionReadStoreWithReadStore(recorder)
			filter.Limit = 10
			_, _ = store.ListAdmissionDecisions(ctx, filter)
			if includeEvidence {
				_, _ = store.ListAdmissionDecisionEvidence(ctx, "decision:d", 10)
			}
		}
	}
	imageList := func(filter supplychain.ContainerImageIdentityFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			filter.Limit = 11
			_, _ = query.NewPostgresContainerImageIdentityStoreWithReadStore(recorder).ListContainerImageIdentities(ctx, filter)
		}
	}
	imageAggregate := func(filter supplychain.ContainerImageIdentityAggregateFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			// The total answers a non-zero count so the bucket statements behind it run.
			recorder.Rows = canned(cannedRead{"SELECT COUNT(DISTINCT digest) AS total\nFROM filtered_supports", row(sql.NullInt64{Int64: 1, Valid: true})})
			store := query.NewPostgresContainerImageIdentityAggregateStoreWithReadStore(recorder)
			_, _ = store.CountContainerImageIdentities(ctx, filter)
			for _, dimension := range []supplychain.ContainerImageIdentityInventoryDimension{
				supplychain.ContainerImageIdentityInventoryByOutcome,
				supplychain.ContainerImageIdentityInventoryByIdentityStrength,
				supplychain.ContainerImageIdentityInventoryByRepository,
			} {
				_, _ = store.ContainerImageIdentityInventory(ctx, filter, dimension, 10, 0)
			}
		}
	}
	auditRun := func(run func(context.Context, auditstore.GovernanceAuditReader)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			run(ctx, auditstore.NewGovernanceAuditReader(recorder))
		}
	}
	fresh := func(run func(context.Context, freshness.FreshnessReadAdmission)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			run(ctx, freshness.NewReadAdmissionWithReadStore(recorder))
		}
	}
	return []probe{
		{"freshness.generation_lifecycle", "scope anchored", fresh(func(ctx context.Context, s freshness.FreshnessReadAdmission) {
			_, _ = s.ListGenerationLifecycle(ctx, generation.LifecycleFilter{ScopeID: "scope:a", Limit: 10})
		})},
		{"audit.events.list", "shared operator, unfiltered", auditRun(func(ctx context.Context, r auditstore.GovernanceAuditReader) {
			_, _ = r.List(ctx, auditstore.GovernanceAuditQuery{OperatorAuthorized: true, Limit: 10, OrderDesc: true})
		})},
		{"audit.events.list", "tenant admin, all filters", auditRun(func(ctx context.Context, r auditstore.GovernanceAuditReader) {
			_, _ = r.List(ctx, auditstore.GovernanceAuditQuery{
				OperatorAuthorized: true, EventType: "auth.denied", Decision: "deny", ReasonCode: "x", CorrelationID: "c",
				Limit: 10, TenantID: "tenant:t",
			})
		})},
		{"audit.summary.read", "shared operator", auditRun(func(ctx context.Context, r auditstore.GovernanceAuditReader) {
			_, _ = r.Summary(ctx)
		})},
		{"audit.summary.read", "tenant admin", auditRun(func(ctx context.Context, r auditstore.GovernanceAuditReader) {
			_, _ = r.SummaryForTenant(ctx, "tenant:t")
		})},
		{"operator.work_items.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListWorkItems(ctx, admin.WorkItemFilter{Limit: 10})
		})},
		{"operator.work_items.list", "all filters", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListWorkItems(ctx, admin.WorkItemFilter{Statuses: []string{"failed"}, ScopeID: "scope:a", Stage: "reducer", FailureClass: "x", Limit: 10})
		})},
		{"operator.dead_letters.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListDeadLetterWorkItems(ctx, admin.DeadLetterListFilter{Limit: 10})
		})},
		{"operator.dead_letters.list", "all filters, granted", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListDeadLetterWorkItems(ctx, admin.DeadLetterListFilter{
				FailureClass: "x", Domain: "d", ScopeID: "scope:a", CollectorKind: "git",
				AllowedRepositoryIDs: granted("repository:r"), AllowedScopeIDs: granted("scope:a"), Limit: 10,
			})
		})},
		{"operator.reducer_input_invalid_facts.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListReducerInputInvalidFacts(ctx, admin.InputInvalidFactListFilter{Limit: 10})
		})},
		{"operator.reducer_input_invalid_facts.list", "all filters, granted", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListReducerInputInvalidFacts(ctx, admin.InputInvalidFactListFilter{
				ScopeID: "scope:a", GenerationID: "g", Domain: "d", FactKind: "k",
				AllowedRepositoryIDs: granted("repository:r"), AllowedScopeIDs: granted("scope:a"), Limit: 10,
			})
		})},
		{"operator.changed_since_poisoned_links.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListChangedSincePoisonedLinks(ctx, admin.ChangedSincePoisonedLinkFilter{Limit: 10})
		})},
		{"operator.changed_since_poisoned_links.list", "all filters, granted", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListChangedSincePoisonedLinks(ctx, admin.ChangedSincePoisonedLinkFilter{
				Status: "poisoned", ScopeID: "scope:a", Cursor: "c",
				AllowedRepositoryIDs: granted("repository:r"), AllowedScopeIDs: granted("scope:a"), Limit: 10,
			})
		})},
		{"operator.replay_events.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListReplayEvents(ctx, admin.ReplayEventFilter{Limit: 10})
		})},
		{"operator.replay_events.list", "all filters", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListReplayEvents(ctx, admin.ReplayEventFilter{ScopeID: "scope:a", WorkItemID: "w", FailureClass: "x", Limit: 10})
		})},
		{"operator.decisions.list", "unfiltered", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListDecisions(ctx, admin.DecisionQueryFilter{Limit: 10})
		})},
		{"operator.decisions.list", "all filters", operator(func(ctx context.Context, s admin.ReadStore) {
			kind := "edge"
			_, _ = s.ListDecisions(ctx, admin.DecisionQueryFilter{RepositoryID: "repository:r", SourceRunID: "run", DecisionType: &kind, Limit: 10})
		})},
		{"operator.decision_evidence.list", "by decision", operator(func(ctx context.Context, s admin.ReadStore) {
			_, _ = s.ListEvidence(ctx, "decision:d")
		})},
		{"admission_decisions.list", "domain anchored", admission(evidence.AdmissionDecisionReadFilter{Domain: "d", ScopeID: "scope:a", GenerationID: "g"}, false)},
		{"admission_decisions.list", "anchor and grants", admission(evidence.AdmissionDecisionReadFilter{
			Domain: "d", ScopeID: "scope:a", AnchorKind: "repository", AnchorID: "repository:r", GenerationID: "g",
			Scoped: true, AllowedRepositoryIDs: granted("repository:r"), AllowedScopeIDs: granted("scope:a"),
		}, false)},
		{"admission_decisions.list", "include evidence", admission(evidence.AdmissionDecisionReadFilter{Domain: "d", ScopeID: "scope:a", GenerationID: "g"}, true)},
		{"supply_chain.container_image_identities.list", "digest anchored", imageList(supplychain.ContainerImageIdentityFilter{Digest: "sha256:d"})},
		{"supply_chain.container_image_identities.list", "all filters, granted", imageList(supplychain.ContainerImageIdentityFilter{
			Digest: "sha256:d", ImageRef: "registry/app:1", SourceRepositoryID: "repository:r", RepositoryID: "oci:r",
			Outcome: "exact_digest", AfterIdentityID: "i0", AllowedSourceRepositoryIDs: granted("repository:r"),
		})},
		{"supply_chain.container_image_identities.list", "empty page, collector readiness", func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = query.NewPostgresCollectorListReadinessStoreWithReadStore(recorder).CollectorConfigured(ctx, scope.CollectorOCIRegistry)
		}},
		{"supply_chain.container_image_identities.aggregate", "digest anchored", imageAggregate(supplychain.ContainerImageIdentityAggregateFilter{Digest: "sha256:d"})},
		{"supply_chain.container_image_identities.aggregate", "all filters, granted", imageAggregate(supplychain.ContainerImageIdentityAggregateFilter{
			Digest: "sha256:d", ImageRef: "registry/app:1", SourceRepositoryID: "repository:r", RepositoryID: "oci:r",
			Outcome: "exact_digest", AllowedSourceRepositoryIDs: granted("repository:r"),
		})},
	}
}
