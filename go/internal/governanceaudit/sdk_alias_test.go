// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package governanceaudit

import (
	"testing"

	sdkgovernanceaudit "github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
)

var (
	_ *ActorClass  = (*sdkgovernanceaudit.ActorClass)(nil)
	_ *Count       = (*sdkgovernanceaudit.Count)(nil)
	_ *Decision    = (*sdkgovernanceaudit.Decision)(nil)
	_ *Event       = (*sdkgovernanceaudit.Event)(nil)
	_ *EventType   = (*sdkgovernanceaudit.EventType)(nil)
	_ *ScopeClass  = (*sdkgovernanceaudit.ScopeClass)(nil)
	_ *Summary     = (*sdkgovernanceaudit.Summary)(nil)
	_ *UnknownEnum = (*sdkgovernanceaudit.UnknownEnum)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if DecisionAllowed != sdkgovernanceaudit.DecisionAllowed ||
		ActorClassOperator != sdkgovernanceaudit.ActorClassOperator ||
		EventTypeReadAuthorization != sdkgovernanceaudit.EventTypeReadAuthorization {
		t.Fatal("governanceaudit constant alias diverged from pinned runtimecontract SDK")
	}

	ev := Event{Type: EventType("future_event")}
	got := UnknownEnums(ev)
	want := sdkgovernanceaudit.UnknownEnums(ev)
	if len(got) != len(want) || (len(got) > 0 && got[0] != want[0]) {
		t.Fatalf("UnknownEnums() = %v, want %v", got, want)
	}
}
