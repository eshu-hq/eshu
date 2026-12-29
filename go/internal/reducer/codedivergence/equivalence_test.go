// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codedivergence

import (
	"reflect"
	"testing"

	contractcodedivergencex "github.com/eshu-hq/eshu/go/internal/contract/code/divergence"
)

var (
	_ = DriftedFindingID
	_ = ApplyRules
	_ = Jaccard
	_ = Admitted
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "AdmittedPair", want: reflect.TypeOf((*AdmittedPair)(nil)).Elem()},
		{name: "MemberRow", want: reflect.TypeOf((*MemberRow)(nil)).Elem()},
		{name: "CandidatePair", want: reflect.TypeOf((*CandidatePair)(nil)).Elem()},
		{name: "CandidateStats", want: reflect.TypeOf((*CandidateStats)(nil)).Elem()},
		{name: "CandidatePage", want: reflect.TypeOf((*CandidatePage)(nil)).Elem()},
		{name: "CandidateLoader", want: reflect.TypeOf((*CandidateLoader)(nil)).Elem()},
		{name: "FindingWriter", want: reflect.TypeOf((*FindingWriter)(nil)).Elem()},
		{name: "DriftedWrite", want: reflect.TypeOf((*DriftedWrite)(nil)).Elem()},
		{name: "DriftedWriteResult", want: reflect.TypeOf((*DriftedWriteResult)(nil)).Elem()},
		{name: "CodeDriftedHandler", want: reflect.TypeOf((*CodeDriftedHandler)(nil)).Elem()},
		{name: "PostgresCodeDriftedWriter", want: reflect.TypeOf((*PostgresCodeDriftedWriter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ReasonSimilarityBelowThreshold,
		ReasonBudgetExhausted,
		ReasonSkippedBucket,
		RuleAdmitDrifted,
		DriftedPack,
		DriftedKind,
		EvidenceTypeSimilarity,
		EvidenceTypeDiffersInRanges,
		FilterNoShingles,
		FilterEqualityDuplicate,
		MaxCandidatesPerEntity,
		MaxBandBucketSize,
		DriftedSimilarityThreshold,
		ReducerDerivedWriteDriftedFindingsBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*MemberRow)(nil)).Elem(), reflect.TypeOf((*contractcodedivergencex.MemberRow)(nil)).Elem(); got != want {
		t.Errorf("MemberRow = %v, want identical to contract MemberRow = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CandidatePair)(nil)).Elem(), reflect.TypeOf((*contractcodedivergencex.CandidatePair)(nil)).Elem(); got != want {
		t.Errorf("CandidatePair = %v, want identical to contract CandidatePair = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CandidateStats)(nil)).Elem(), reflect.TypeOf((*contractcodedivergencex.CandidateStats)(nil)).Elem(); got != want {
		t.Errorf("CandidateStats = %v, want identical to contract CandidateStats = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CandidatePage)(nil)).Elem(), reflect.TypeOf((*contractcodedivergencex.CandidatePage)(nil)).Elem(); got != want {
		t.Errorf("CandidatePage = %v, want identical to contract CandidatePage = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CandidateLoader)(nil)).Elem(), reflect.TypeOf((*contractcodedivergencex.CandidateLoader)(nil)).Elem(); got != want {
		t.Errorf("CandidateLoader = %v, want identical to contract CandidateLoader = %v", got, want)
	}
}
