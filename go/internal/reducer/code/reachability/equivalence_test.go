// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"reflect"
	"testing"

	contractcodeintelx "github.com/eshu-hq/eshu/go/internal/contract/code/intel"
)

var _ = BuildCodeRootVerdicts

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CodeReachabilityInputLoader", want: reflect.TypeOf((*CodeReachabilityInputLoader)(nil)).Elem()},
		{name: "CodeReachabilityRowWriter", want: reflect.TypeOf((*CodeReachabilityRowWriter)(nil)).Elem()},
		{name: "CodeReachabilityProjectionRunnerConfig", want: reflect.TypeOf((*CodeReachabilityProjectionRunnerConfig)(nil)).Elem()},
		{name: "CodeReachabilityProjectionResult", want: reflect.TypeOf((*CodeReachabilityProjectionResult)(nil)).Elem()},
		{name: "CodeReachabilityProjectionRunner", want: reflect.TypeOf((*CodeReachabilityProjectionRunner)(nil)).Elem()},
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
		BuildCodeReachabilityRows,
		BuildCodeReachabilityRowsWithStats,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*CodeReachabilityProjectionInput)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeReachabilityProjectionInput)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeReachabilityProjectionInput = %v, want identical to contract CodeReachabilityProjectionInput = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeReachabilityProjectionStats)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeReachabilityProjectionStats)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeReachabilityProjectionStats = %v, want identical to contract CodeReachabilityProjectionStats = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeReachabilityRoot)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeReachabilityRoot)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeReachabilityRoot = %v, want identical to contract CodeReachabilityRoot = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeReachabilityEdge)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeReachabilityEdge)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeReachabilityEdge = %v, want identical to contract CodeReachabilityEdge = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeReachabilityRow)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeReachabilityRow)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeReachabilityRow = %v, want identical to contract CodeReachabilityRow = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RubyClassEntity)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.RubyClassEntity)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("RubyClassEntity = %v, want identical to contract RubyClassEntity = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeRootVerdictBasis)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeRootVerdictBasis)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeRootVerdictBasis = %v, want identical to contract CodeRootVerdictBasis = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeRootVerdictRow)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeRootVerdictRow)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeRootVerdictRow = %v, want identical to contract CodeRootVerdictRow = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CodeRootVerdictStats)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.CodeRootVerdictStats)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CodeRootVerdictStats = %v, want identical to contract CodeRootVerdictStats = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RubyRailsRouteFacts)(nil)).Elem(), reflect.TypeOf((*contractcodeintelx.RubyRailsRouteFacts)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("RubyRailsRouteFacts = %v, want identical to contract RubyRailsRouteFacts = %v", got, want)
	}
}

func sameValue(got, want any) bool {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	if gv.Kind() == reflect.Func || wv.Kind() == reflect.Func {
		return gv.Kind() == wv.Kind() && gv.Pointer() == wv.Pointer()
	}
	return reflect.DeepEqual(got, want)
}

func TestContractAliasValueEquivalence(t *testing.T) {
	if got, want := any(BuildCodeReachabilityRows), any(contractcodeintelx.BuildCodeReachabilityRows); !sameValue(got, want) {
		t.Errorf("BuildCodeReachabilityRows = %v, want identical to contract BuildCodeReachabilityRows = %v", got, want)
	}
	if got, want := any(BuildCodeReachabilityRowsWithStats), any(contractcodeintelx.BuildCodeReachabilityRowsWithStats); !sameValue(got, want) {
		t.Errorf("BuildCodeReachabilityRowsWithStats = %v, want identical to contract BuildCodeReachabilityRowsWithStats = %v", got, want)
	}
	if got, want := any(CodeRootKindRubyRailsControllerAction), any(contractcodeintelx.CodeRootKindRubyRailsControllerAction); !sameValue(got, want) {
		t.Errorf("CodeRootKindRubyRailsControllerAction = %v, want identical to contract CodeRootKindRubyRailsControllerAction = %v", got, want)
	}
}
