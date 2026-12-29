// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intel

import (
	"reflect"
	"testing"
)

var (
	_ = BuildCodeReachabilityRows
	_ = BuildCodeReachabilityRowsWithStats
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CodeReachabilityProjectionInput", want: reflect.TypeOf((*CodeReachabilityProjectionInput)(nil)).Elem()},
		{name: "CodeReachabilityProjectionStats", want: reflect.TypeOf((*CodeReachabilityProjectionStats)(nil)).Elem()},
		{name: "CodeReachabilityRoot", want: reflect.TypeOf((*CodeReachabilityRoot)(nil)).Elem()},
		{name: "CodeReachabilityEdge", want: reflect.TypeOf((*CodeReachabilityEdge)(nil)).Elem()},
		{name: "CodeReachabilityRow", want: reflect.TypeOf((*CodeReachabilityRow)(nil)).Elem()},
		{name: "RubyClassEntity", want: reflect.TypeOf((*RubyClassEntity)(nil)).Elem()},
		{name: "CodeRootVerdictBasis", want: reflect.TypeOf((*CodeRootVerdictBasis)(nil)).Elem()},
		{name: "CodeRootVerdictRow", want: reflect.TypeOf((*CodeRootVerdictRow)(nil)).Elem()},
		{name: "CodeRootVerdictStats", want: reflect.TypeOf((*CodeRootVerdictStats)(nil)).Elem()},
		{name: "RubyRailsRouteFacts", want: reflect.TypeOf((*RubyRailsRouteFacts)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		CodeReachabilityStateReachable,
		CodeReachabilityStateAmbiguous,
		CodeReachabilityTruncationNoRoots,
		CodeReachabilityTruncationMaxVisited,
		CodeReachabilityTruncationMaxDepth,
		CodeRootKindRubyRailsControllerAction,
		CodeRootVerdictConfirmed,
		CodeRootVerdictDowngraded,
		ReasonRouteUnreachable,
		RouteEvidenceNoData,
		RouteEvidenceAmbiguous,
		RouteEvidenceRouted,
		RouteEvidenceUnrouted,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
