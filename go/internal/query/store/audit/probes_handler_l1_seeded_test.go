// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestStorelessRuleSkipsOnlyNoStoreCapabilities is the seeded pair for the
// reads-a-store guard, run as one case so the skip cannot widen unseen. Two
// planted probes that never read go through the guard together with one
// no-store set naming only seedNoStore. RED: the one filed under an ordinary
// capability is reported, so the audit still refuses a probe that proves
// nothing. GREEN: the one filed under seedNoStore is not, because the no-store
// rule (read nothing) governs it in handlerProbeProblems.
func TestStorelessRuleSkipsOnlyNoStoreCapabilities(t *testing.T) {
	silent := plantedNoStoreProbe("never reads", func(*http.Request, *audit.GraphRecorder, bool) bool { return false })
	ordinary := silent
	ordinary.capability = "seed.ordinary"
	probes := append(ordinary.handlerProbes(), silent.handlerProbes()...)
	used := map[string]audit.Used{}
	for _, p := range probes {
		got, _ := handlerUsed(p)
		used[p.capability] = audit.Union(used[p.capability], got)
	}
	got := noAnswerProblems(map[string][]string{seedNoStore: {statusFixed}, "seed.ordinary": {audit.StoreGraph}},
		map[string]bool{seedNoStore: true}, nil, used)
	if !slices.ContainsFunc(got, func(p string) bool {
		return strings.HasPrefix(p, "seed.ordinary: every probe classifies to no store")
	}) {
		t.Errorf("RED: an ordinary capability whose probes read nothing passes beside a no-store one: %v", got)
	}
	if slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, seedNoStore+":") }) {
		t.Errorf("GREEN: the no-store capability fails the reads-a-store guard: %v", got)
	}
}

// TestPortGuardAcceptsAKeylessLiteral is the seeded pair for the port guard's
// literal lookup. completeCoreReadRouter builds the visualization handler as
// &VisualizationHandler{}: a literal with no keys, which wires no port. GREEN:
// productionPorts finds it with no ports and its classified handler reports no
// gap. RED: a literal name serve_router.go never builds is still absent, and
// the keyless handler with its Reads field unclassified still reports it.
func TestPortGuardAcceptsAKeylessLiteral(t *testing.T) {
	production := productionPorts(t)
	spec := probedHandlerPorts[reflect.TypeFor[query.VisualizationHandler]()]
	ports, ok := production[spec.literal]
	if !ok || len(ports) != 0 {
		t.Fatalf("GREEN: productionPorts[%q] = %v, %v; want an empty port list for the keyless literal", spec.literal, ports, ok)
	}
	if gaps := portGaps(&query.VisualizationHandler{}, spec, ports); len(gaps) != 0 {
		t.Errorf("GREEN: the keyless visualization handler reports gaps: %v", gaps)
	}
	if _, ok := production["NoSuchProbeHandler"]; ok {
		t.Error("RED: productionPorts reports a literal serve_router.go never builds")
	}
	unclassified := spec
	unclassified.unset = nil
	if gaps := portGaps(&query.VisualizationHandler{}, unclassified, ports); !slices.ContainsFunc(gaps, func(g string) bool {
		return strings.Contains(g, "Reads is neither wired by production nor classified")
	}) {
		t.Errorf("RED: an unclassified field of a keyless handler passes: %v", gaps)
	}
}

// TestMergeHandlerPortsRefusesACollision is the seeded pair for the port
// table merge. RED: merging the no-store entries into a table that already
// covers the visualization handler fails and leaves that entry unchanged.
// GREEN: merging them into an empty table adds every entry.
func TestMergeHandlerPortsRefusesACollision(t *testing.T) {
	visualization := reflect.TypeFor[query.VisualizationHandler]()
	prior := handlerPorts{literal: "prior"}
	taken := map[reflect.Type]handlerPorts{visualization: prior}
	if err := mergeHandlerPorts(taken, l1HandlerPorts); err == nil {
		t.Error("RED: a colliding handler type merges without an error")
	}
	if taken[visualization].literal != "prior" {
		t.Errorf("RED: the colliding entry was replaced: %+v", taken[visualization])
	}
	empty := map[reflect.Type]handlerPorts{}
	if err := mergeHandlerPorts(empty, l1HandlerPorts); err != nil || len(empty) != len(l1HandlerPorts) {
		t.Errorf("GREEN: merge into an empty table = %v with %d of %d entries", err, len(empty), len(l1HandlerPorts))
	}
}
