// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Wave 45B (#12920/#11944) drift guard: every fact_records scan in the
// secrets/IAM Postgres readers reads a closed set of reducer_* fact kinds
// (verified against facts.DomainFamilyForFactKind below), so each scan
// carries the matching reducer_derived partition-pruning predicate. The
// $1-bound kinds are compile-time constants at every call site.

func TestSecretsDomainFamilyKindMapping(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{
		secretsIAMSecretAccessPathFactKind,
		secretsIAMPrivilegePostureObservationFactKind,
		secretsIAMPostureGapFactKind,
		secretsIAMIdentityTrustChainFactKind,
		"reducer_secrets_iam_vault_cloud_bridge",
	} {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(facts.DomainFamilyReducerDerived) {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want reducer_derived", kind, family)
		}
	}
}

func TestSecretsDomainFamilyPruningOnePerScan(t *testing.T) {
	t.Parallel()
	queries := map[string]struct {
		sql       string
		predicate string
	}{
		"accessPaths": {
			listSecretsIAMSecretAccessPathsQuery,
			"fact.domain_family = 'reducer_derived'",
		},
		"privilegePosture": {
			listSecretsIAMPrivilegePostureObservationsQuery,
			"fact.domain_family = 'reducer_derived'",
		},
		"postureGaps": {
			listSecretsIAMPostureGapsQuery,
			"fact.domain_family = 'reducer_derived'",
		},
		"summary": {
			fmt.Sprintf(secretsIAMPostureSummaryQueryTemplate, "state"),
			"fact.domain_family = 'reducer_derived'",
		},
		"trustChains": {
			listSecretsIAMIdentityTrustChainsQuery,
			"fact.domain_family = 'reducer_derived'",
		},
	}
	for name, q := range queries {
		scans := strings.Count(q.sql, "FROM fact_records")
		if scans == 0 {
			t.Fatalf("%s: no fact_records scan", name)
		}
		// Each scan's alias carries its own predicate; count every
		// alias-qualified reducer_derived predicate in the statement.
		got := strings.Count(q.sql, ".domain_family = 'reducer_derived'")
		if got != scans {
			t.Errorf("%s: domain_family predicates = %d, want %d (one per scan):\n%s", name, got, scans, q.sql)
		}
		if !strings.Contains(q.sql, q.predicate) {
			t.Errorf("%s: missing primary predicate %q", name, q.predicate)
		}
	}
	// Sub-scan aliases prune on their own alias.
	if !strings.Contains(listSecretsIAMSecretAccessPathsQuery, "chain_fact.domain_family = 'reducer_derived'") {
		t.Errorf("accessPaths chain_fact sub-scan missing its predicate")
	}
	if got := strings.Count(listSecretsIAMIdentityTrustChainsQuery, "sap.domain_family = 'reducer_derived'"); got != 2 {
		t.Errorf("trustChains sap sub-scan predicates = %d, want 2", got)
	}
}
