// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"errors"
	"reflect"
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"
)

// TestReducerContractAliasesLayer0 pins the Wave 1A inversion: every symbol
// this package re-exports must resolve to the identical Layer 0 definition
// in go/internal/contract/domain, so storage adapters can import the
// contract directly without changing behavior.
func TestReducerContractAliasesLayer0(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		got  any
		want any
	}{
		{"Intent", Intent{}, contractdomain.Intent{}},
		{"FailureRecord", FailureRecord{}, contractdomain.FailureRecord{}},
		{"Result", Result{}, contractdomain.Result{}},
		{"CrossScopeChangedKeys", CrossScopeChangedKeys{}, contractdomain.CrossScopeChangedKeys{}},
		{"CrossScopeInterest", CrossScopeInterest{}, contractdomain.CrossScopeInterest{}},
		{"ResolvedReadFingerprint", ResolvedReadFingerprint{}, contractdomain.ResolvedReadFingerprint{}},
		{"AWSDriftReopenSnapshot", AWSDriftReopenSnapshot{}, contractdomain.AWSDriftReopenSnapshot{}},
		{"EC2PostureCandidate", EC2PostureCandidate{}, contractdomain.EC2PostureCandidate{}},
		{"GenerationNotYetActiveError", GenerationNotYetActiveError{}, contractdomain.GenerationNotYetActiveError{}},
		{"Domain", Domain(""), contractdomain.Domain("")},
	} {
		if reflect.TypeOf(tc.got) != reflect.TypeOf(tc.want) {
			t.Fatalf("%s must alias contract/domain.%s", tc.name, tc.name)
		}
	}

	if IntentStatusClaimed != contractdomain.IntentStatusClaimed {
		t.Fatal("IntentStatusClaimed must alias the Layer 0 value")
	}
	if ResultStatusSuperseded != contractdomain.ResultStatusSuperseded {
		t.Fatal("ResultStatusSuperseded must alias the Layer 0 value")
	}
	if SharedEdgeTargetNotReadyFailureClass != contractdomain.SharedEdgeTargetNotReadyFailureClass {
		t.Fatal("SharedEdgeTargetNotReadyFailureClass must alias the Layer 0 value")
	}
	if MaxCrossScopeTargetingKeys != contractdomain.MaxCrossScopeTargetingKeys {
		t.Fatal("MaxCrossScopeTargetingKeys must alias the Layer 0 value")
	}
	if CrossScopeCompletionMergeKeysSQL != contractdomain.CrossScopeCompletionMergeKeysSQL {
		t.Fatal("CrossScopeCompletionMergeKeysSQL must alias the Layer 0 value")
	}
	if EmptyResolvedReadFingerprint != contractdomain.EmptyResolvedReadFingerprint {
		t.Fatal("EmptyResolvedReadFingerprint must alias the Layer 0 value")
	}
	if EmptyARNInputFingerprint != contractdomain.EmptyARNInputFingerprint {
		t.Fatal("EmptyARNInputFingerprint must alias the Layer 0 value")
	}
	if DeployableUnitCorrelationLogicVersion != contractdomain.DeployableUnitCorrelationLogicVersion {
		t.Fatal("DeployableUnitCorrelationLogicVersion must alias the Layer 0 value")
	}
	if !errors.Is(ErrExecutionClaimRejected, contractdomain.ErrExecutionClaimRejected) {
		t.Fatal("ErrExecutionClaimRejected must alias the Layer 0 sentinel")
	}

	if reflect.ValueOf(IsRetryable).Pointer() != reflect.ValueOf(contractdomain.IsRetryable).Pointer() {
		t.Fatal("IsRetryable must alias the Layer 0 func")
	}
	if reflect.ValueOf(TransientSQLState).Pointer() != reflect.ValueOf(contractfailure.TransientSQLState).Pointer() {
		t.Fatal("TransientSQLState must alias the Layer 0 func")
	}
	if reflect.ValueOf(BuildCrossScopeChangedKeys).Pointer() != reflect.ValueOf(contractdomain.BuildCrossScopeChangedKeys).Pointer() {
		t.Fatal("BuildCrossScopeChangedKeys must alias the Layer 0 func")
	}
	if reflect.ValueOf(MergeCrossScopeChangedKeys).Pointer() != reflect.ValueOf(contractdomain.MergeCrossScopeChangedKeys).Pointer() {
		t.Fatal("MergeCrossScopeChangedKeys must alias the Layer 0 func")
	}
	if reflect.ValueOf(BuildCrossScopeInterest).Pointer() != reflect.ValueOf(contractdomain.BuildCrossScopeInterest).Pointer() {
		t.Fatal("BuildCrossScopeInterest must alias the Layer 0 func")
	}
	if reflect.ValueOf(ComputeARNInputFingerprint).Pointer() != reflect.ValueOf(contractdomain.ComputeARNInputFingerprint).Pointer() {
		t.Fatal("ComputeARNInputFingerprint must alias the Layer 0 func")
	}
	if reflect.ValueOf(ParseDomain).Pointer() != reflect.ValueOf(contractdomain.ParseDomain).Pointer() {
		t.Fatal("ParseDomain must alias the Layer 0 func")
	}
}
