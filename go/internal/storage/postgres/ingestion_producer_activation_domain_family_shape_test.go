// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestProducerActivationPrunesDomainFamily13121 pins the #13121 Slice 2
// shape: every fact_records scan in the producer-activation reopen listings
// and the evidence probe (ingestion_producer_activation_config.go and
// ingestion_producer_activation_sql.go) prunes by domain_family while still
// admitting pre-524 NULL rows. Single-family scans use
// (alias.domain_family = '<family>' OR alias.domain_family IS NULL);
// multi-family OCI scans use
// (alias.domain_family IN (...) OR alias.domain_family IS NULL).
func TestProducerActivationPrunesDomainFamily13121(t *testing.T) {
	t.Parallel()

	single := func(alias, family string) string {
		return "(" + alias + ".domain_family = '" + family + "' OR " + alias + ".domain_family IS NULL)"
	}
	// The OCI keyed kinds span three families (cloud_infra, code,
	// kubernetes_runtime); the IN list is sorted ascending like
	// goReachabilityDomainFamilyPredicate.
	multi := func(alias string) string {
		return "(" + alias + ".domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR " + alias + ".domain_family IS NULL)"
	}
	cases := []struct {
		name string
		sql  string
		want []string
	}{
		{
			"owed config kinds",
			producerOwedConfigKindsQuery,
			[]string{single("config_fact", "code")},
		},
		{
			"config linkage conjunct",
			producerConfigLinkageConjunct,
			[]string{
				single("aws_fact", "cloud_infra"),
				single("state_fact", "cloud_infra"),
			},
		},
		{
			"owed drift ARNs",
			producerOwedDriftARNsQuery,
			[]string{single("state_fact", "cloud_infra")},
		},
		{
			"drift linkage conjunct",
			producerDriftLinkageConjunct,
			[]string{single("aws_fact", "cloud_infra")},
		},
		{
			"owed OCI keys",
			producerOwedOCIKeysQuery,
			[]string{
				multi("owed_fact"),
				multi("prev"),
				multi("tomb"),
			},
		},
		{
			"OCI linkage conjunct",
			producerOCILinkageConjunct,
			[]string{multi("consumer_fact")},
		},
		{
			"evidence probe",
			producerEvidenceExistsQuery,
			[]string{multi("fact")},
		},
		{
			"tombstone arm predecessor",
			producerTombstoneEvidenceArmSQL,
			[]string{multi("prev")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.want {
				if !strings.Contains(tc.sql, want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}

// TestProducerActivationDomainFamilyDriftGuard13121 fails closed when the
// canonical fact_kind -> domain_family mapping drifts from the families the
// #13121 Slice 2 predicates pin. Every fact_kind the reopen listings scan
// must resolve via facts.DomainFamilyForFactKind to exactly the family in
// the shape test above.
func TestProducerActivationDomainFamilyDriftGuard13121(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		"file":                               "code",
		"aws_resource":                       "cloud_infra",
		"aws_relationship":                   "cloud_infra",
		"content_entity":                     "code",
		"terraform_state_resource":           "cloud_infra",
		"oci_registry.image_manifest":        "kubernetes_runtime",
		"oci_registry.image_index":           "kubernetes_runtime",
		"oci_registry.image_tag_observation": "kubernetes_runtime",
		"aws_image_reference":                "cloud_infra",
		"azure_image_reference":              "cloud_infra",
		"gcp_image_reference":                "cloud_infra",
		"kubernetes_live.pod_template":       "kubernetes_runtime",
	}
	for kind, family := range want {
		if got, err := facts.DomainFamilyForFactKind(kind); err != nil || got != family {
			t.Errorf("DomainFamilyForFactKind(%q) = (%q, %v), want (%q, nil)", kind, got, err, family)
		}
	}
	// The OCI and evidence-probe IN lists must hold exactly the distinct
	// families of the kinds they scan, derived from the shipped constants
	// themselves — never hand-copied — so a new kind fails closed instead
	// of going false-green. producerKeyedFactKinds bounds the owed and
	// consumer key scans; producerEvidenceFactKindsFromFilter applied to
	// the composed core predicate bounds the evidence probe.
	keyed := producerKeyedFactKindList13121()
	if len(keyed) == 0 {
		t.Fatal("parsed zero kinds from producerKeyedFactKinds")
	}
	kinds := append(keyed, producerEvidenceFactKindsFromFilter(producerEvidenceCoreSQL)...)
	for _, kind := range kinds {
		if _, ok := want[kind]; !ok {
			t.Errorf("kind %q scanned by the reopen reads has no pinned family in the drift guard", kind)
		}
	}
	seen := map[string]struct{}{}
	var families []string
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	// The shape pins the sorted set; insertion order above is irrelevant.
	sorted := []string{"cloud_infra", "code", "kubernetes_runtime"}
	if len(seen) != len(sorted) {
		t.Fatalf("distinct OCI families = %v, want %v", families, sorted)
	}
	for _, family := range sorted {
		if _, ok := seen[family]; !ok {
			t.Fatalf("distinct OCI families = %v, want %v", families, sorted)
		}
	}
}

// producerKeyedFactKindList13121 parses the shipped producerKeyedFactKinds
// IN-list literal into its kind names, in list order, so the drift guard
// tracks the constant instead of a hand-copied list.
func producerKeyedFactKindList13121() []string {
	var kinds []string
	for _, match := range producerKeyedFactKindLiteral13121.FindAllStringSubmatch(producerKeyedFactKinds, -1) {
		kinds = append(kinds, match[1])
	}
	return kinds
}

var producerKeyedFactKindLiteral13121 = regexp.MustCompile(`'([^']*)'`)
