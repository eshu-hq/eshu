// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import "testing"

func TestValidateFirstPartyCoreAndSharedFactKinds(t *testing.T) {
	t.Parallel()

	aws := validEntry()
	aws.ComponentID = "dev.eshu.collector.aws-cloud"
	aws.Publisher = "eshu-hq"
	aws.LifecycleChannel = ChannelFirstParty
	aws.EmittedFacts = []FactClaim{
		{Kind: "aws_resource", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
		{Kind: "observability.source_instance", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
	}

	grafana := validEntry()
	grafana.ComponentID = "dev.eshu.collector.grafana"
	grafana.Publisher = "eshu-hq"
	grafana.LifecycleChannel = ChannelFirstParty
	grafana.CollectorKinds = []string{"grafana"}
	grafana.Telemetry.MetricsPrefix = "eshu_dp_grafana_"
	grafana.EmittedFacts = []FactClaim{
		{Kind: "observability.source_instance", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
	}

	// Positive: eshu-hq first-party entries with core-owned undotted + shared kinds pass.
	report := Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{aws, grafana},
	})
	if !report.Valid {
		t.Fatalf("Validate(first-party) valid = false, issues = %+v", report.Issues)
	}

	// Negative 1: non-eshu-hq publisher claiming first-party channel fails closed
	// on both the channel and every core-owned emitted fact kind (undotted and dotted).
	spoofed := aws
	spoofed.Publisher = "acme"
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{spoofed},
	})
	if report.Valid ||
		!hasIssueAt(report.Issues, IssueUnsupportedChannel, "entries[0].lifecycleChannel") ||
		!hasIssueAt(report.Issues, IssueUnsupportedFactKind, "entries[0].emittedFacts[0].kind") ||
		!hasIssueAt(report.Issues, IssueUnsupportedFactKind, "entries[0].emittedFacts[1].kind") {
		t.Fatalf("Validate(spoofed first-party) = %+v, want unsupported_channel and unsupported_fact_kind on both emittedFacts[0..1]", report)
	}

	// Negative 2: non-first-party eshu-hq entry still fails closed on both
	// undotted (aws_resource) and dotted (observability.source_instance) core kinds.
	community := aws
	community.LifecycleChannel = ChannelCommunityMaintained
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{community},
	})
	if report.Valid ||
		!hasIssueAt(report.Issues, IssueUnsupportedFactKind, "entries[0].emittedFacts[0].kind") ||
		!hasIssueAt(report.Issues, IssueUnsupportedFactKind, "entries[0].emittedFacts[1].kind") {
		t.Fatalf("Validate(community core kind) = %+v, want unsupported_fact_kind on both emittedFacts[0..1]", report)
	}

	// Negative 3: community entry colliding with a first-party emitted fact kind
	// fails in both [first-party, community] and [community, first-party] order.
	fpShared := aws
	fpShared.EmittedFacts = []FactClaim{
		{Kind: "community.shared.record", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
	}
	commShared := validEntry()
	commShared.EmittedFacts = []FactClaim{
		{Kind: "community.shared.record", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
	}
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{fpShared, commShared},
	})
	if report.Valid || !hasIssueAt(report.Issues, IssueDuplicateFactKind, "entries[1].emittedFacts[0].kind") {
		t.Fatalf("Validate(first-party + community duplicate) = %+v, want duplicate_fact_kind on entries[1].emittedFacts[0].kind", report)
	}
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{commShared, fpShared},
	})
	if report.Valid || !hasIssueAt(report.Issues, IssueDuplicateFactKind, "entries[1].emittedFacts[0].kind") {
		t.Fatalf("Validate(community + first-party duplicate) = %+v, want duplicate_fact_kind on entries[1].emittedFacts[0].kind", report)
	}
	// Negative 4: a single first-party entry repeating the same emitted fact kind fails.
	dupSelf := aws
	dupSelf.EmittedFacts = []FactClaim{
		{Kind: "aws_resource", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
		{Kind: "aws_resource", SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"}},
	}
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{dupSelf},
	})
	if report.Valid || !hasIssueAt(report.Issues, IssueDuplicateFactKind, "entries[0].emittedFacts[1].kind") {
		t.Fatalf("Validate(first-party self duplicate) = %+v, want duplicate_fact_kind on entries[0].emittedFacts[1].kind", report)
	}
}

func hasIssueAt(issues []Issue, code IssueCode, field string) bool {
	for _, issue := range issues {
		if issue.Code == code && issue.Field == field {
			return true
		}
	}
	return false
}
