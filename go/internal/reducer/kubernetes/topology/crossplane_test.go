// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func platformFact(t *testing.T, id string, payload map[string]any) facts.Envelope {
	t.Helper()
	return facts.Envelope{
		FactID:        id,
		FactKind:      cloud.KubernetesPlatformResourceFactKind,
		SchemaVersion: cloud.KubernetesPlatformResourceSchemaVersion,
		Payload:       payload,
	}
}

func TestBuildProjectsCrossplanePlatformResourcesAndIgnoresOtherFamilies(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		// Dynamic Crossplane managed resource (family == crossplane).
		platformFact(t, "f-rds", map[string]any{
			"object_id":              "k8s:c1:rds-orders",
			"cluster_id":             "c1",
			"namespace":              "",
			"name":                   "orders-db",
			"uid":                    "u-rds",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane",
			"kind":                   "Instance",
			"conditions": []map[string]any{
				{"type": "Ready", "status": "True", "reason": "Available", "message": "secret-leak-must-not-appear"},
				{"type": "Synced", "status": "False", "reason": "ReconcileError", "message": "raw-msg"},
			},
			"crossplane": map[string]any{
				"package_ref":            "https://user:pass@registry.example.com/crossplane/provider-aws:v1.0.0",
				"provider_ref_name":      "aws-default",
				"credential_secret_name": "aws-creds",
				"claim_ref_name":         "orders-claim",
				"composite_ref_name":     "xorders-abc12",
			},
			"correlation_anchors": []string{
				"arn:aws:rds:us-east-1:111111111111:db:orders-db",
				"orders-db",
			},
		}),
		// Static Crossplane configuration (OCI digest preserved).
		platformFact(t, "f-cfg", map[string]any{
			"object_id":              "k8s:c1:cfg-platform",
			"cluster_id":             "c1",
			"name":                   "platform-ref",
			"group_version_resource": "pkg.crossplane.io/v1/configurations",
			"family":                 "crossplane",
			"kind":                   "Configuration",
			"crossplane": map[string]any{
				"package_ref": "xpkg.upbound.io/org/platform@sha256:abcdef1234567890",
			},
			"correlation_anchors": []string{"arn:aws:s3:::should-not-bridge"},
		}),
		// Non-crossplane families ignored without error.
		platformFact(t, "f-argo", map[string]any{
			"object_id":              "k8s:c1:appproject-default",
			"cluster_id":             "c1",
			"namespace":              "argocd",
			"name":                   "default",
			"group_version_resource": "argoproj.io/v1alpha1/appprojects",
			"family":                 "argocd",
			"kind":                   "AppProject",
		}),
		platformFact(t, "f-karpenter", map[string]any{
			"object_id":              "k8s:c1:nodepool-default",
			"cluster_id":             "c1",
			"name":                   "default",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"family":                 "karpenter",
			"kind":                   "NodePool",
		}),
		platformFact(t, "f-grafana", map[string]any{
			"object_id":              "k8s:c1:grafana-dash",
			"cluster_id":             "c1",
			"namespace":              "monitoring",
			"name":                   "overview",
			"group_version_resource": "grafana.integreatly.org/v1beta1/grafanadashboards",
			"family":                 "grafana",
			"kind":                   "GrafanaDashboard",
		}),
		// Malformed dynamic Crossplane resource (denied core group) -> quarantined, not fatal.
		platformFact(t, "f-bad-group", map[string]any{
			"object_id":              "k8s:c1:bad-secret",
			"cluster_id":             "c1",
			"name":                   "bad",
			"group_version_resource": "apps/v1/deployments",
			"family":                 "crossplane",
			"kind":                   "Deployment",
		}),
	}

	snap, err := Build(envelopes)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if len(snap.Quarantined) != 1 || snap.Quarantined[0].FactID != "f-bad-group" {
		t.Fatalf("Quarantined = %#v, want only f-bad-group", snap.Quarantined)
	}
	rows := snap.Nodes[crossplaneResourceLabel]
	if len(rows) != 2 {
		t.Fatalf("len(KubernetesCrossplaneResource) = %d, want 2: %#v", len(rows), rows)
	}
	byUID := map[string]map[string]any{}
	for _, r := range rows {
		byUID[rowString(r, "uid")] = r
	}
	rds := byUID["k8s:c1:rds-orders"]
	if rds == nil {
		t.Fatalf("missing k8s:c1:rds-orders row: %#v", rows)
	}
	if rds["kind"] != "Instance" || rds["api_version"] != "rds.aws.upbound.io/v1beta1" ||
		rds["group_version_resource"] != "rds.aws.upbound.io/v1beta1/instances" ||
		rds["provider_ref_name"] != "aws-default" || rds["credential_secret_name"] != "aws-creds" ||
		rds["claim_ref_name"] != "orders-claim" || rds["composite_ref_name"] != "xorders-abc12" ||
		rds["ready_status"] != "True" || rds["synced_status"] != "False" {
		t.Fatalf("unexpected rds row fields: %#v", rds)
	}
	if rds["package_ref"] != "https://registry.example.com/crossplane/provider-aws:v1.0.0" {
		t.Fatalf("package_ref = %v, want credential-stripped URL", rds["package_ref"])
	}
	if _, leaked := rds["correlation_anchors"]; leaked {
		t.Fatal("correlation_anchors must NOT be stored on the Neo4j node row")
	}
	if _, leaked := rds["conditions"]; leaked {
		t.Fatal("raw conditions must NOT be stored on the Neo4j node row")
	}
	cfg := byUID["k8s:c1:cfg-platform"]
	if cfg["package_ref"] != "xpkg.upbound.io/org/platform@sha256:abcdef1234567890" {
		t.Fatalf("OCI digest package_ref = %v, want preserved digest", cfg["package_ref"])
	}
	if len(snap.Bridge.CrossplaneResources) != 2 {
		t.Fatalf("Bridge.CrossplaneResources = %#v, want 2 entries", snap.Bridge.CrossplaneResources)
	}

	// Fatal schema major skew must fail Build.
	skew := platformFact(t, "f-skew", map[string]any{
		"object_id":              "k8s:c1:skew",
		"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
		"family":                 "crossplane",
		"kind":                   "Instance",
	})
	skew.SchemaVersion = "2.0.0"
	if _, err := Build([]facts.Envelope{skew}); err == nil {
		t.Fatal("Build() accepted schema major 2.0.0, want fatal schema skew error")
	}
}

func TestResolveAWSBridgesCrossplaneCorrelationAnchorARN(t *testing.T) {
	t.Parallel()

	rdsARN := "arn:aws:rds:us-east-1:111111111111:db:orders-db"
	iamARN := "arn:aws:iam::111111111111:role/orders-app"
	s3ARN := "arn:aws:s3:::orders-artifacts"
	govARN := "arn:aws-us-gov:rds:us-east-1:111111111111:db:gov-db"
	wrongRegionARN := "arn:aws:rds:us-west-2:111111111111:db:west-db"
	wrongAcctARN := "arn:aws:rds:us-east-1:222222222222:db:other-acct"
	ambigARN := "arn:aws:rds:us-east-1:111111111111:db:ambig-db"
	missingARN := "arn:aws:rds:us-east-1:111111111111:db:missing-db"
	staticARN := "arn:aws:rds:us-east-1:111111111111:db:static-control-plane"

	snap, err := Build([]facts.Envelope{
		// Establish cluster c1 AWS scope = (111111111111, us-east-1) via Node.
		envelope(t, cloud.KubernetesNodeFactKind, "f-node", map[string]any{
			"object_id": "node-1", "cluster_id": "c1", "name": "ip-10-0-0-1", "provider_id": "aws:///us-east-1a/i-1",
		}),
		// Positive regional RDS + non-ARN anchor (must ignore non-ARN).
		platformFact(t, "f-cr-rds", map[string]any{
			"object_id": "cr:rds", "cluster_id": "c1", "name": "orders-db",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{rdsARN, "orders-db", "arn:custom:foo:bar"},
		}),
		// Positive global IAM role (empty region in ARN and "global" candidate region).
		platformFact(t, "f-cr-iam", map[string]any{
			"object_id": "cr:iam", "cluster_id": "c1", "name": "orders-role",
			"group_version_resource": "platform.example.org/v1alpha1/xirsaroles",
			"family":                 "crossplane", "kind": "XIRSARole",
			"correlation_anchors": []string{iamARN},
		}),
		// Positive global S3 bucket (empty ARN region segment).
		platformFact(t, "f-cr-s3", map[string]any{
			"object_id": "cr:s3", "cluster_id": "c1", "name": "orders-bucket",
			"group_version_resource": "s3.aws.upbound.io/v1beta1/buckets",
			"family":                 "crossplane", "kind": "Bucket",
			"correlation_anchors": []string{s3ARN},
		}),
		// Positive aws-us-gov partition ARN.
		platformFact(t, "f-cr-gov", map[string]any{
			"object_id": "cr:gov", "cluster_id": "c1", "name": "gov-db",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{govARN},
		}),
		// Negative: cross-region / cross-account filtered out by cluster AWS scope.
		platformFact(t, "f-cr-wrong-scope", map[string]any{
			"object_id": "cr:wrong-scope", "cluster_id": "c1", "name": "wrong-scope",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{wrongRegionARN, wrongAcctARN},
		}),
		// Negative: ambiguous (2 distinct AWS UIDs for same ARN).
		platformFact(t, "f-cr-ambig", map[string]any{
			"object_id": "cr:ambig", "cluster_id": "c1", "name": "ambig",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{ambigARN},
		}),
		// Negative: unresolved ARN.
		platformFact(t, "f-cr-missing", map[string]any{
			"object_id": "cr:missing", "cluster_id": "c1", "name": "missing",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{missingARN},
		}),
		// Negative: static pkg.crossplane.io Configuration MUST NOT bridge.
		platformFact(t, "f-cr-pkg", map[string]any{
			"object_id": "cr:pkg", "cluster_id": "c1", "name": "pkg-cfg",
			"group_version_resource": "pkg.crossplane.io/v1/configurations",
			"family":                 "crossplane", "kind": "Configuration",
			"correlation_anchors": []string{staticARN},
		}),
		// Negative: static providerconfigs MUST NOT bridge.
		platformFact(t, "f-cr-pc", map[string]any{
			"object_id": "cr:pc", "cluster_id": "c1", "name": "aws-pc",
			"group_version_resource": "aws.upbound.io/v1beta1/providerconfigs",
			"family":                 "crossplane", "kind": "ProviderConfig",
			"correlation_anchors": []string{staticARN},
		}),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}

	lookup := &fakeLookup{
		aws: []facts.Envelope{
			awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
			awsResource(testAccount, testRegion, "aws_rds_db_instance", "orders-db", rdsARN, rdsARN),
			awsResource(testAccount, "global", "aws_iam_role", "orders-app", iamARN, iamARN),
			awsResource(testAccount, "", "aws_s3_bucket", "orders-artifacts", s3ARN, s3ARN),
			awsResource(testAccount, testRegion, "aws_rds_db_instance", "gov-db", govARN, govARN),
			awsResource(testAccount, "us-west-2", "aws_rds_db_instance", "west-db", wrongRegionARN, wrongRegionARN),
			awsResource("222222222222", testRegion, "aws_rds_db_instance", "other-acct", wrongAcctARN, wrongAcctARN),
			awsResource(testAccount, testRegion, "aws_rds_db_instance", "ambig-1", ambigARN, ambigARN),
			awsResource(testAccount, testRegion, "aws_rds_db_cluster", "ambig-2", ambigARN, ambigARN),
			awsResource(testAccount, testRegion, "aws_rds_db_instance", "static-cp", staticARN, staticARN),
		},
	}

	got := resolve(t, lookup, snap)
	var crossplaneBridges []string
	for _, row := range got.Rows {
		if rowString(row, "source_label") != crossplaneResourceLabel {
			continue
		}
		if rowString(row, "relationship_type") != relBackedBy || rowString(row, "target_label") != cloudResourceLabel ||
			rowString(row, "resolution_method") != "crossplane_correlation_anchor_arn" {
			t.Fatalf("unexpected crossplane bridge shape: %#v", row)
		}
		crossplaneBridges = append(crossplaneBridges,
			rowString(row, "source_uid")+"->"+rowString(row, "target_key")+"@"+rowString(row, "match_key"))
	}
	want := []string{
		"cr:gov->" + uidOf(testAccount, testRegion, "aws_rds_db_instance", "gov-db") + "@" + govARN,
		"cr:iam->" + uidOf(testAccount, "global", "aws_iam_role", "orders-app") + "@" + iamARN,
		"cr:rds->" + uidOf(testAccount, testRegion, "aws_rds_db_instance", "orders-db") + "@" + rdsARN,
		"cr:s3->" + uidOf(testAccount, "", "aws_s3_bucket", "orders-artifacts") + "@" + s3ARN,
	}
	if !slices.Equal(crossplaneBridges, want) {
		t.Fatalf("crossplane bridges =\n%v\nwant:\n%v", crossplaneBridges, want)
	}
	if slices.Contains(lookup.awsARNs, staticARN) {
		t.Fatalf("static Crossplane control-plane ARN %q was queried; pkg.crossplane.io and providerconfigs must be excluded", staticARN)
	}
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("Skipped[ambiguous] = %d, want 1", got.Skipped[skipAmbiguous])
	}
	if got.Skipped[skipUnresolved] != 3 {
		t.Errorf("Skipped[unresolved] = %d, want 3 (wrongRegion + wrongAcct + missing)", got.Skipped[skipUnresolved])
	}
	wantOutcomes := map[string]int{crossplaneOutcomeLinked: 4, skipUnresolved: 3, skipAmbiguous: 1}
	for outcome, count := range wantOutcomes {
		if got.CrossplaneAWSOutcomes[outcome] != count {
			t.Errorf("CrossplaneAWSOutcomes[%s] = %d, want %d (all: %v)", outcome, got.CrossplaneAWSOutcomes[outcome], count, got.CrossplaneAWSOutcomes)
		}
	}
	if !slices.Contains(got.Sources[crossplaneResourceLabel], "cr:rds") {
		t.Errorf("Sources[%s] missing cr:rds: %v", crossplaneResourceLabel, got.Sources[crossplaneResourceLabel])
	}
}
