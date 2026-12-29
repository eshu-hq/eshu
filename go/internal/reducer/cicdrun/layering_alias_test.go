// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"testing"

	cicdcontract "github.com/eshu-hq/eshu/go/internal/contract/cicd"
)

func TestCICDCompletionContractAliases(t *testing.T) {
	t.Parallel()

	if CompletionChangedSignal != cicdcontract.CompletionChangedSignal ||
		PayloadKeyCompletionOwed != cicdcontract.PayloadKeyCompletionOwed ||
		PayloadKeyCompletionOwedAttempt != cicdcontract.PayloadKeyCompletionOwedAttempt {
		t.Fatal("cicd completion constants diverged from contract/cicd")
	}
	if cicdcontract.ShouldEmitCompletion(true, nil) {
		t.Fatal("superseded result must not emit completion")
	}
}
