// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestCloudInventoryDomainFamilyPruningMatchesFactKind is the #11944 drift
// guard for the cloud inventory readers: the canonical identity fact kind
// maps to reducer_derived, and both built queries carry that pruning
// predicate next to their fact_kind clause.
func TestCloudInventoryDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()
	family, err := facts.DomainFamilyForFactKind(cloudInventoryFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", cloudInventoryFactKind, err)
	}
	if family != string(facts.DomainFamilyReducerDerived) {
		t.Fatalf("cloudInventoryFactKind %q maps to family %q, want reducer_derived", cloudInventoryFactKind, family)
	}
	predicate := "fact_records.domain_family = '" + family + "'"

	identitiesSQL, _ := buildCloudInventoryIdentitiesSQL(cloudInventoryFilter{AllScopes: true})
	if scans := strings.Count(identitiesSQL, "FROM fact_records"); scans == 0 || strings.Count(identitiesSQL, predicate) != scans {
		t.Errorf("buildCloudInventoryIdentitiesSQL %q count = %d, want %d (one per fact_records scan)", predicate, strings.Count(identitiesSQL, predicate), scans)
	}
	probeSQL, _ := buildCloudInventoryPreRolloutProbeSQL(cloudInventoryFilter{AllScopes: true})
	if scans := strings.Count(probeSQL, "FROM fact_records"); scans == 0 || strings.Count(probeSQL, predicate) != scans {
		t.Errorf("buildCloudInventoryPreRolloutProbeSQL %q count = %d, want %d (one per fact_records scan)", predicate, strings.Count(probeSQL, predicate), scans)
	}
}

// TestCloudResourceFactIDProbesStayUnpruned pins the deliberate #11944 skip
// for the owner-ledger fact_id probes and the shared active-fact helpers:
// those scans carry no fact_kind constraint (the helpers serve both
// reducer_derived and cloud_infra callers), so no closed domain_family set
// exists and a predicate could silently drop an authorized source fact.
func TestCloudResourceFactIDProbesStayUnpruned(t *testing.T) {
	t.Parallel()
	listSQL, _ := buildCloudResourceIdentityListQuery(CloudResourceListPageFilter{AllScopes: true, Limit: 10})
	currentSQL, _ := buildCloudResourceCurrentInventoryQuery([]string{"uid-1"}, true, nil, nil)
	digestSQL, _ := buildCloudResourceRuntimeDigestQuery([]string{"sha256:x"}, true, nil, nil)
	for name, sql := range map[string]string{
		"identityList":    listSQL,
		"currentUIDs":     currentSQL,
		"runtimeDigest":   digestSQL,
		"activeFactJoin":  cloudResourceActiveFactJoinAs("fact"),
		"activeFactWhere": cloudResourceActiveFactWhereAs("fact"),
	} {
		if strings.Contains(sql, "domain_family") {
			t.Errorf("%s gained a domain_family predicate; the fact_id-only probe is unbounded by fact_kind and must stay unpruned", name)
		}
		if !strings.Contains(sql, "fact_records") && name != "activeFactWhere" {
			t.Errorf("%s no longer references fact_records", name)
		}
	}
}
