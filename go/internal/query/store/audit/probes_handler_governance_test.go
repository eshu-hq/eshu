// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// governanceAdmissionHandlerProbes drives the audit & admission family
// (admission_decisions.list, audit.events.list, audit.summary.read) through
// their production-wired handlers (#11212).
//
// admission_decisions.list serves both GET /api/v0/evidence/admission-decisions
// and GET /api/v0/investigations/deployable-unit/packet on EvidenceHandler.
// The include_evidence variant seeds one admission_decisions row so the
// handler walks the per-decision evidence query and measures both declared
// tables (admission_decisions and admission_decision_evidence).
//
// audit.events.list and audit.summary.read serve GET /api/v0/auth/admin/audit/*
// on AdminIdentityReadHandler and require either shared-operator or all-scope
// tenant-admin authentication. Each base probe attaches that AuthContext so
// the unscoped run reaches GovernanceAuditReader; scopedGrantProbes overrides
// AuthContext via requestContext with each non-admin scoped grant (403, no
// read, permitted for scoped variants).
func governanceAdmissionHandlerProbes() []handlerProbe {
	const (
		decisionsBase = "/api/v0/evidence/admission-decisions?domain=deployable_unit_correlation&scope_id=scope:r&generation_id=g"
		packetBase    = "/api/v0/investigations/deployable-unit/packet?scope_id=scope:r&generation_id=g"
	)
	sharedAuth := auth.AuthContext{Mode: auth.AuthModeShared}
	tenantAdminAuth := auth.AuthContext{
		Mode:      auth.AuthModeBrowserSession,
		AllScopes: true,
		TenantID:  "t",
	}
	evidenceGet := func(variant, target string) handlerProbe {
		return handlerProbe{"admission_decisions.list", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredEvidenceHandler(sql, graph), target, "")
		}}
	}
	auditGet := func(capability, variant string, caller auth.AuthContext, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			ctx = auth.ContextWithAuthContext(ctx, caller)
			return serve(ctx, wiredAdminIdentityReadHandler(sql), target, "")
		}}
	}
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return []handlerProbe{
		evidenceGet("domain anchored", decisionsBase+"&limit=10"),
		evidenceGet("anchor and state",
			decisionsBase+"&state=admitted&anchor_kind=repository&anchor_id="+canonicalProbeRepo+"&limit=10"),
		{
			"admission_decisions.list", "include evidence",
			func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				sql.Rows = canned(cannedRead{"FROM admission_decisions", row(
					"decision:1", "deployable_unit_correlation", "admitted", "admitted",
					"scope:r", "g", "repository", canonicalProbeRepo, "service", "service:1",
					0.9, "high", "exact", "fresh", probeObservedAt, "",
					[]byte("[]"), "none", "", []byte("{}"), []byte("{}"), "v1", ts, ts,
				)})
				return serve(ctx, wiredEvidenceHandler(sql, graph), decisionsBase+"&include_evidence=true&limit=10", "")
			},
		},
		evidenceGet("deployable unit packet", packetBase+"&limit=10"),
		evidenceGet("deployable unit packet, repository", packetBase+"&repository_id="+canonicalProbeRepo+"&limit=10"),
		auditGet("audit.events.list", "shared operator, unfiltered", sharedAuth,
			"/api/v0/auth/admin/audit/events?limit=10"),
		auditGet("audit.events.list", "tenant admin, all filters", tenantAdminAuth,
			"/api/v0/auth/admin/audit/events?event_type=auth.denied&decision=deny&reason_code=x"+
				"&occurred_after=2026-01-01T00:00:00Z&occurred_before=2026-01-02T00:00:00Z&limit=10&offset=5"),
		auditGet("audit.summary.read", "shared operator", sharedAuth,
			"/api/v0/auth/admin/audit/summary"),
		auditGet("audit.summary.read", "tenant admin", tenantAdminAuth,
			"/api/v0/auth/admin/audit/summary"),
	}
}

// TestGovernanceAdmissionHandlerProbesCatchUndeclaredRead is the seeded
// RED/GREEN pair for the audit & admission family (#11212). RED: each probed
// capability fails a planted declaration missing a store its route reads.
// GREEN: the matrix declarations pass the family probes as measured, and
// wiredAdminIdentityReadHandler sets both Store and Audit ports.
func TestGovernanceAdmissionHandlerProbesCatchUndeclaredRead(t *testing.T) {
	if h := wiredAdminIdentityReadHandler(&audit.Recorder{}); h.Store == nil || h.Audit == nil {
		t.Fatalf("wiredAdminIdentityReadHandler left Store=%v or Audit=%v nil", h.Store != nil, h.Audit != nil)
	}
	declared := declaredStores(t)
	probes := governanceAdmissionHandlerProbes()
	measured := measureProbes(probes)
	drops := []struct{ capability, store string }{
		{"admission_decisions.list", "read_table:admission_decisions"},
		{"admission_decisions.list", "read_table:admission_decision_evidence"},
		{"audit.events.list", "read_table:governance_audit_events"},
		{"audit.summary.read", "read_table:governance_audit_events"},
	}
	for _, d := range drops {
		planted := map[string][]string{}
		for capability, stores := range declared {
			planted[capability] = stores
		}
		planted[d.capability] = withoutStore(declared[d.capability], d.store)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), d.capability), func(p string) bool {
			return strings.Contains(p, d.store)
		}) {
			t.Errorf("RED: %s without %s passes its probes", d.capability, d.store)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, d := range drops {
		for _, problem := range problemsNaming(green, d.capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
