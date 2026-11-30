// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"os"
	"testing"
)

// uniformHotLeverLanded reports whether the drain lever has landed in this
// tree. The drain acceptance pins the exact pre-lever binding admission
// (45 idents) while the lever is absent; once the lever lands, the pin
// relaxes to a lower bound so the higher admission the lever exists to
// deliver does not fail the fixture. It lives here, not in the drain live
// test, because a proof file that reads the environment directly is
// flagged mixed-mechanism by the enrollment guard.
func uniformHotLeverLanded() bool {
	return os.Getenv("ESHU_UNIFORM_HOT_LEVER_LANDED") != ""
}

// uniformHotLeverCostMargin is the physical-cost improvement a candidate
// drain lever must show beyond admission growth before the drain acceptance
// trusts it. A metering-only change cuts metered scanned copies while the
// physical rate barely moves (Decision-6: 73->71 shared buffers on the
// fallback arm, 23->23 on TOP-1, admission flat at 45); the margin keeps
// that accounting-only shaping RED even if a future predicate edit loosens
// the strict admission-rise gate.
const uniformHotLeverCostMargin = 0.10

// uniformHotLeverAccepts reports whether a before/after tick pair proves a
// real drain lever: admission per tick rose AND a physical per-admitted cost
// fell by more than the cost margin. The cost must be a physical rate —
// shared buffers or wall per admitted identifier — never metered scanned
// copies. Decision-6 is the negative shape this encodes: a ~9x metered
// scanned cut (225->25) with flat admission and flat buffers (73->71
// fallback, 23->23 TOP-1, issue record) must stay RED, as must an
// admission rise with a flat physical cost and a cost drop inside the
// margin, so accounting-only shaping can never flip it.
func uniformHotLeverAccepts(admittedBefore, admittedAfter int64, costPerAdmittedBefore, costPerAdmittedAfter float64) bool {
	if admittedBefore <= 0 || admittedAfter <= 0 {
		return false
	}
	if costPerAdmittedBefore <= 0 || costPerAdmittedAfter <= 0 {
		return false
	}
	return admittedAfter > admittedBefore && costPerAdmittedAfter < costPerAdmittedBefore*(1-uniformHotLeverCostMargin)
}

// TestUniformHotLeverAcceptsPhysicalLeverOnly is the Decision-6 negative
// leg for #11867: it feeds the recorded live-generation-prune numbers
// (metered scanned 225->25 per ident, buffers ~flat, admission flat at the
// 10k budget) into the drain acceptance predicate and requires RED, plus
// the admission-rise-with-flat-cost metering case, the within-margin cost
// drop, the degenerate inputs, and the real-lever calibration row.
//
// Hermetic on purpose: the prune it encodes was rejected as a drain fix,
// so no live re-run of it may green anything. It carries no Live suffix
// and opens no database, so the reducer-contention gate does not select
// it; the drain acceptance in the uniform-hot drain live test is the live
// consumer of the predicate.
func TestUniformHotLeverAcceptsPhysicalLeverOnly(t *testing.T) {
	t.Parallel()
	// Decision-6 issue-record numbers: the prune cut metered scanned copies
	// 225->25 per identifier while shared buffers per admitted identifier
	// barely moved and admission stayed flat — accounting only, must stay RED.
	if uniformHotLeverAccepts(45, 45, 73.0/45, 71.0/45) {
		t.Error("metering-only cut accepted on the fallback arm (45->45 admitted, buffers 73->71): Decision-6 must stay RED")
	}
	if uniformHotLeverAccepts(45, 45, 23.0/45, 23.0/45) {
		t.Error("metering-only cut accepted on the TOP-1 arm (45->45 admitted, buffers 23->23): Decision-6 must stay RED")
	}
	// An admission rise with a flat physical cost is still metering-only
	// shaping (recounting, not cheaper probing): must stay RED.
	if uniformHotLeverAccepts(45, 50, 1.0, 1.0) {
		t.Error("admission-rise metering accepted (45->50 admitted, cost flat): Decision-6 must stay RED")
	}
	// A cost drop inside the margin is noise, not a lever: must stay RED.
	if uniformHotLeverAccepts(45, 90, 1.0, 0.95) {
		t.Error("within-margin cost drop accepted (45->90 admitted, cost 1.0->0.95 inside the 10% margin): must stay RED")
	}
	// Degenerate inputs never accept.
	for name, tc := range map[string][4]float64{
		"zero baseline admission":  {0, 45, 2, 1},
		"zero current admission":   {45, 0, 2, 1},
		"zero baseline cost":       {45, 90, 0, 1},
		"zero current cost":        {45, 90, 2, 0},
		"negative baseline cost":   {45, 90, -2, 1},
		"admission flat cost down": {45, 45, 2, 1},
		"admission up cost flat":   {45, 90, 1, 1},
		"admission down cost down": {90, 45, 2, 1},
	} {
		if uniformHotLeverAccepts(int64(tc[0]), int64(tc[1]), tc[2], tc[3]) {
			t.Errorf("%s accepted: admitted %v->%v cost %v->%v must stay RED", name, tc[0], tc[1], tc[2], tc[3])
		}
	}
	// A real lever — admission rises AND physical cost per admitted falls
	// past the margin — accepts: the shape the fill-completion plus budget
	// co-design must show.
	if !uniformHotLeverAccepts(45, 135, 200.0, 100.0) {
		t.Error("real lever rejected: admitted 45->135 with cost/admitted 200->100 must accept")
	}
}
