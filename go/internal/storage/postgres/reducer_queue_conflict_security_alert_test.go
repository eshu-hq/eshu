// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestSecurityAlertReconciliationConflictPartition isolates partitioned
// org-wide security_alert_reconciliation intents from the coarse (scope,
// scopeID) fence shared with supply_chain_impact and from sibling partitions,
// while preserving the existing (scope, scopeID) fence for unpartitioned
// single-repo intents (#8827, #12475).
func TestSecurityAlertReconciliationConflictPartition(t *testing.T) {
	t.Parallel()

	const orgScope = "security-alert:github-org:example-org"
	const repoScope = "security-alert:github:example-org/api"

	impactDomain, impactKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   orgScope,
		Domain:    reducer.DomainSupplyChainImpact,
		EntityKey: "supply_chain_impact:" + orgScope,
	})
	partADomain, partAKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   orgScope,
		Domain:    reducer.DomainSecurityAlertReconciliation,
		EntityKey: "security_alert_reconciliation:" + orgScope + ":part:aaaaaaaaaaaaaaaa",
	})
	partARetryDomain, partARetryKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   orgScope,
		Domain:    reducer.DomainSecurityAlertReconciliation,
		EntityKey: "security_alert_reconciliation:" + orgScope + ":part:aaaaaaaaaaaaaaaa",
	})
	partBDomain, partBKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   orgScope,
		Domain:    reducer.DomainSecurityAlertReconciliation,
		EntityKey: "security_alert_reconciliation:" + orgScope + ":part:bbbbbbbbbbbbbbbb",
	})

	if partADomain == impactDomain && partAKey == impactKey {
		t.Fatalf("partitioned alert reconciliation shares conflict fence (%q, %q) with supply_chain_impact; org-wide impact backlog starves alert readback", partADomain, partAKey)
	}
	if partADomain != partBDomain {
		t.Fatalf("sibling partitions diverged conflict domains: %q vs %q", partADomain, partBDomain)
	}
	if partAKey == partBKey {
		t.Fatalf("disjoint alert partitions share conflict key %q; partitions serialize behind each other", partAKey)
	}
	if partADomain != partARetryDomain || partAKey != partARetryKey {
		t.Fatalf("same partition retry diverged conflict key: (%q,%q) vs (%q,%q)", partADomain, partAKey, partARetryDomain, partARetryKey)
	}

	// Unpartitioned single-repo intents must retain (scope, scopeID) (#8827),
	// even if a scope string contains ":part:" without a 16-hex digest suffix.
	singleDomain, singleKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   repoScope,
		Domain:    reducer.DomainSecurityAlertReconciliation,
		EntityKey: "security_alert_reconciliation:" + repoScope,
	})
	if singleDomain != reducerConflictDomainScope || singleKey != repoScope {
		t.Fatalf("unpartitioned single-repo conflict = (%q, %q), want (%q, %q)", singleDomain, singleKey, reducerConflictDomainScope, repoScope)
	}
	const literalPartScope = "security-alert:github:example-org/svc:part:not-a-digest"
	literalDomain, literalKey := reducerConflictDomainKey(runtime.ReducerIntent{
		ScopeID:   literalPartScope,
		Domain:    reducer.DomainSecurityAlertReconciliation,
		EntityKey: "security_alert_reconciliation:" + literalPartScope,
	})
	if literalDomain != reducerConflictDomainScope || literalKey != literalPartScope {
		t.Fatalf("non-partition literal :part: scope conflict = (%q, %q), want (%q, %q)", literalDomain, literalKey, reducerConflictDomainScope, literalPartScope)
	}
}
