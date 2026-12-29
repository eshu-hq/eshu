// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package completionstore

import (
	"testing"

	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

func TestScopeCompletionUsesLayer0CrossScopeContract(t *testing.T) {
	t.Parallel()

	if crossscopecontract.ReadinessWaitMaxKeys <= 0 {
		t.Fatalf("unexpected ReadinessWaitMaxKeys %d", crossscopecontract.ReadinessWaitMaxKeys)
	}
}

// TestScopeCompletionUsesLayer0DomainPort pins the Wave 1A inversion: the
// completion domains the fanout and queue paths embed resolve to the
// identical Layer 0 definitions.
func TestScopeCompletionUsesLayer0DomainPort(t *testing.T) {
	t.Parallel()

	if contractdomain.DomainCodeValueFlowRefresh != "code_value_flow_refresh" {
		t.Fatalf("DomainCodeValueFlowRefresh = %q", contractdomain.DomainCodeValueFlowRefresh)
	}
	if contractdomain.DomainAWSResourceMaterialization != "aws_resource_materialization" {
		t.Fatalf("DomainAWSResourceMaterialization = %q", contractdomain.DomainAWSResourceMaterialization)
	}
}
