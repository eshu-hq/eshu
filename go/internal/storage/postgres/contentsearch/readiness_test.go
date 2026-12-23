// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"strings"
	"testing"
	"time"

	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

func TestIndexStateBuildEligibleTruthTable(t *testing.T) {
	t.Parallel()

	const stale = 15 * time.Minute
	cases := []struct {
		name       string
		state      indexState
		wantBuild  bool
		wantReason string
	}{
		{"missing row", indexState{}, false, ReasonNoStateRow},
		{"ready", indexState{Found: true, State: stateReady, BuildStarted: true, BuildAge: time.Hour}, false, ReasonReady},
		{"not_built", indexState{Found: true, State: stateNotBuilt}, true, ReasonEligible},
		{"failed", indexState{Found: true, State: stateFailed, BuildStarted: true, BuildAge: time.Minute}, true, ReasonEligible},
		{"fresh building", indexState{Found: true, State: stateBuilding, BuildStarted: true, BuildAge: time.Minute}, false, ReasonBuildingLive},
		{"building at threshold", indexState{Found: true, State: stateBuilding, BuildStarted: true, BuildAge: stale}, false, ReasonBuildingLive},
		{"stale building", indexState{Found: true, State: stateBuilding, BuildStarted: true, BuildAge: stale + time.Second}, true, ReasonEligible},
		{"building without start", indexState{Found: true, State: stateBuilding}, true, ReasonEligible},
		{"unknown state", indexState{Found: true, State: "rebuilding"}, false, ReasonUnknownState},
	}
	for _, tc := range cases {
		build, reason := tc.state.buildEligible(stale)
		if build != tc.wantBuild || reason != tc.wantReason {
			t.Errorf("%s: buildEligible() = (%t, %q), want (%t, %q)", tc.name, build, reason, tc.wantBuild, tc.wantReason)
		}
	}
}

func TestDrainStateDrainedTruthTable(t *testing.T) {
	t.Parallel()

	drained := drainState{HasContent: true, HasWork: true, HasCompletedProjectorWork: true}
	cases := []struct {
		name       string
		mutate     func(*drainState)
		wantOK     bool
		wantReason string
	}{
		{"drained with content", func(*drainState) {}, true, ReasonEligible},
		{"content empty", func(d *drainState) { d.HasContent = false }, false, ReasonContentEmpty},
		{"no work yet", func(d *drainState) { d.HasWork = false }, false, ReasonQueueEmpty},
		{"open work", func(d *drainState) { d.HasOpenWork = true }, false, ReasonQueueOpen},
		{"no completed projector work", func(d *drainState) { d.HasCompletedProjectorWork = false }, false, ReasonNoProjectorWork},
		{"open shared projection work", func(d *drainState) { d.HasOpenSharedWork = true }, false, ReasonSharedOpen},
		{"content empty wins over drained queue", func(d *drainState) { d.HasContent = false; d.HasOpenWork = true }, false, ReasonContentEmpty},
	}
	for _, tc := range cases {
		state := drained
		tc.mutate(&state)
		ok, reason := state.drained()
		if ok != tc.wantOK || reason != tc.wantReason {
			t.Errorf("%s: drained() = (%t, %q), want (%t, %q)", tc.name, ok, reason, tc.wantOK, tc.wantReason)
		}
	}
}

func TestReadDrainStateSQLUsesOutstandingStatuses(t *testing.T) {
	t.Parallel()

	probe := "IN (" + queuestore.OutstandingStatusesSQL + ")"
	if !strings.Contains(readDrainStateSQL, probe) {
		t.Fatalf("readDrainStateSQL %q does not contain %q", readDrainStateSQL, probe)
	}
	if strings.Contains(readDrainStateSQL, "status <> 'succeeded'") {
		t.Fatalf("readDrainStateSQL %q still excludes by non-succeeded status", readDrainStateSQL)
	}
}
