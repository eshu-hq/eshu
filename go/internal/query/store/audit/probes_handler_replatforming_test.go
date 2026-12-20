// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// replatformingHandlerProbes drives the four replatforming capabilities
// (replatforming.ownership.candidates, replatforming.plan.readiness,
// replatforming.rollups.readiness, replatforming.selector_inventory) through
// the production-wired IaCHandler (#11212).
//
// The three POST routes reuse the IaC management store over active AWS runtime
// drift reducer facts (requiring a valid 12-digit account_id or aws: scope_id,
// plus scope_kind on the plan route); the selector inventory route reads active
// AWS collector scopes and reducer finding counts via GET.
func replatformingHandlerProbes() []handlerProbe {
	post := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredIaCHandler(sql, graph), target, body)
		}}
	}
	get := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredIaCHandler(sql, graph), target, "")
		}}
	}
	const (
		probeScope = "aws:" + probeAccount + ":us-east-1:ec2"
		accountReq = `{"account_id":"` + probeAccount + `","limit":10}`
		scopeReq   = `{"scope_id":"` + probeScope + `","region":"us-east-1","finding_kinds":["unmanaged_cloud_resource"],"limit":10,"offset":5}`
		planAcct   = `{"scope_kind":"account","account_id":"` + probeAccount + `","limit":10}`
		planScope  = `{"scope_kind":"service","scope_id":"` + probeScope + `","service_name":"checkout","limit":10,"offset":5}`
	)
	return []handlerProbe{
		post("replatforming.ownership.candidates", "account", "/api/v0/replatforming/ownership-packets", accountReq),
		post("replatforming.ownership.candidates", "scope and filters", "/api/v0/replatforming/ownership-packets", scopeReq),
		post("replatforming.plan.readiness", "account scope", "/api/v0/replatforming/plans", planAcct),
		post("replatforming.plan.readiness", "service scope", "/api/v0/replatforming/plans", planScope),
		post("replatforming.rollups.readiness", "account", "/api/v0/replatforming/rollups", accountReq),
		post("replatforming.rollups.readiness", "scope and filters", "/api/v0/replatforming/rollups", scopeReq),
		get("replatforming.selector_inventory", "default page", "/api/v0/replatforming/selectors?limit=10"),
		get("replatforming.selector_inventory", "offset page", "/api/v0/replatforming/selectors?limit=10&offset=5"),
	}
}

// TestReplatformingHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN
// pair for the replatforming family (#11212). RED: each capability fails a
// planted declaration missing fact_records_reducer. GREEN: the matrix
// declarations pass the family probes as measured.
func TestReplatformingHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := replatformingHandlerProbes()
	measured := measureProbes(probes)
	capabilities := []string{
		"replatforming.ownership.candidates",
		"replatforming.plan.readiness",
		"replatforming.rollups.readiness",
		"replatforming.selector_inventory",
	}
	for _, capability := range capabilities {
		planted := map[string][]string{}
		for capID, stores := range declared {
			planted[capID] = stores
		}
		planted[capability] = withoutStore(declared[capability], audit.StoreFactRecordsReducer)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), capability), func(p string) bool {
			return strings.Contains(p, audit.StoreFactRecordsReducer)
		}) {
			t.Errorf("RED: %s without %s passes its probes", capability, audit.StoreFactRecordsReducer)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, capability := range capabilities {
		for _, problem := range problemsNaming(green, capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
