// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

func ssmHostFakeRow(factID, kind string, payloadJSON string) []any {
	return []any{
		factID, "aws-ssm://111111111111/us-east-1", "gen-ssm-1", kind, factID + "-stable", "1.0.0",
		"aws_ssm", int64(0), "high", "aws_ssm", factID + "-src", "", "",
		time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), false, []byte(payloadJSON),
	}
}

func TestFactStoreSSMHostMethodsAndTruncation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{
					ssmHostFakeRow("app-1", cloud.SSMHostApplicationFactKind, `{"instance_id":"i-1","name":"apache-tomcat-8.5.50","version":"8.5.50"}`),
					ssmHostFakeRow("app-2", cloud.SSMHostApplicationFactKind, `{"instance_id":"i-2","name":"apache-tomcat-8.5.51","version":"8.5.51"}`),
				},
			},
			{
				rows: [][]any{
					ssmHostFakeRow("plat-1", cloud.SSMHostPlatformFactKind, `{"instance_id":"i-1","platform_name":"AmazonLinux","platform_version":"2"}`),
				},
			},
		},
	}
	store := NewFactStore(db)
	apps, truncApps, err := store.ListActiveSSMHostApplicationFacts(ctx, ssmhostfacts.PackageFilter{
		Names:                []string{"apache-tomcat"},
		NamePrefixes:         []string{"apache-tomcat-"},
		CaseInsensitiveNames: true,
		Limit:                1,
	})
	if err != nil {
		t.Fatalf("ListActiveSSMHostApplicationFacts: %v", err)
	}
	if !truncApps || len(apps) != 1 || apps[0].FactID != "app-1" {
		t.Fatalf("ListActiveSSMHostApplicationFacts = (len=%d trunc=%v), want (1, true)", len(apps), truncApps)
	}
	if !strings.Contains(db.queries[0].query, "LIKE $2 ESCAPE '\\'") || strings.Contains(db.queries[0].query, "UNNEST(") {
		t.Fatalf("expected explicit prefix LIKE ESCAPE clause without UNNEST in SQL:\n%s", db.queries[0].query)
	}

	hosts, skippedHosts, truncHosts, err := store.ListSSMHostFactEnvelopes(ctx, []string{"i-1"}, 10)
	if err != nil {
		t.Fatalf("ListSSMHostFactEnvelopes: %v", err)
	}
	if skippedHosts != 0 || truncHosts || len(hosts) != 1 || hosts[0].FactID != "plat-1" {
		t.Fatalf("ListSSMHostFactEnvelopes = (len=%d skipped=%d trunc=%v), want (1, 0, false)", len(hosts), skippedHosts, truncHosts)
	}
}

func TestCanonicalKeyAnd13SegmentCPEProbesAlignWithAffectedProductSQL(t *testing.T) {
	t.Parallel()

	args := supplyChainImpactCanonicalKeyArgs("fact.payload", "")
	if !strings.Contains(args, "CASE WHEN COALESCE(fact.payload->>'subject_digest', '') = ''") ||
		!strings.Contains(args, "fact.payload->>'provenance'") ||
		!strings.Contains(args, "'subject_id'") ||
		!strings.Contains(args, "'host_instance_id'") {
		t.Fatalf("supplyChainImpactCanonicalKeyArgs missing non-digest host/subject discriminator or provenance fallback:\n%s", args)
	}

	mavenProbes := cpe.WildcardProbesForMavenDependency(correlation.PackageManifestDependency{
		DependencyName: "org.apache.struts:struts2-core",
		PackageManager: "maven",
	})
	hostProbes := cpe.WildcardProbesForAppName("apache-tomcat")
	allProbes := append(mavenProbes, hostProbes...)
	for _, probe := range allProbes {
		if got := strings.Count(probe, ":"); got != 12 {
			t.Fatalf("wildcard probe %q has %d colons, want 12 (13 CPE 2.3 segments)", probe, got)
		}
		if !strings.HasSuffix(probe, ":*:*:*:*:*:*:*:*") {
			t.Fatalf("wildcard probe %q must end with 8 canonical wildcard fields", probe)
		}
	}

	filter := supplychaincore.SupplyChainImpactFactFilter{ProductCriteria: allProbes}
	values := supplyChainImpactParamValues(filter)
	branch := supplyChainImpactBranch(t, factimpact.BranchAffectedProductCriteria)
	bound := supplyChainImpactBranchValues(branch, values, filter)
	gotCriteria, ok := bound[factimpact.ProductCriteria].([]string)
	if !ok || !slices.Contains(gotCriteria, "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*") || !slices.Contains(gotCriteria, "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*") {
		t.Fatalf("BranchAffectedProductCriteria bound criteria = %v, want 13-segment probes", gotCriteria)
	}
	if !strings.Contains(branch.SQL, "fact.payload->>'criteria'") {
		t.Fatalf("BranchAffectedProductCriteria SQL missing exact criteria arm:\n%s", branch.SQL)
	}
}
