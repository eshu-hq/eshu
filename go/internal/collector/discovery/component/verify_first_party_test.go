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

	// Negative 1: non-eshu-hq publisher claiming first-party channel fails closed.
	spoofed := aws
	spoofed.Publisher = "acme"
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{spoofed},
	})
	if report.Valid || !hasIssue(report.Issues, IssueUnsupportedChannel) || !hasIssue(report.Issues, IssueUnsupportedFactKind) {
		t.Fatalf("Validate(spoofed first-party) = %+v, want unsupported_channel + unsupported_fact_kind", report)
	}

	// Negative 2: non-first-party eshu-hq entry still fails closed on core-owned kinds.
	community := aws
	community.LifecycleChannel = ChannelCommunityMaintained
	report = Validate(Index{
		APIVersion: indexAPIVersion,
		Kind:       indexKind,
		Entries:    []Entry{community},
	})
	if report.Valid || !hasIssue(report.Issues, IssueUnsupportedFactKind) {
		t.Fatalf("Validate(community core kind) = %+v, want unsupported_fact_kind", report)
	}
}
