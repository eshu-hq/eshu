// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestProjectPlatformResourceAcceptsCrossplaneAWSManagedRoles proves the
// group-qualified "roles" exception: an Upbound AWS IAM Role managed resource
// (iam.aws.upbound.io and the namespaced iam.aws.m.upbound.io) is a Crossplane
// managed resource, not a Kubernetes RBAC Role, and projects as kind Role.
func TestProjectPlatformResourceAcceptsCrossplaneAWSManagedRoles(t *testing.T) {
	t.Parallel()

	for _, gvr := range []string{
		"iam.aws.upbound.io/v1beta1/roles",
		"iam.aws.m.upbound.io/v1beta1/roles",
	} {
		t.Run(gvr, func(t *testing.T) {
			t.Parallel()
			env := platformEnvelope(t, "f-mr-role", objectPayload("mr-role", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": gvr,
				"kind":                   "Role",
				"correlation_anchors":    []string{"arn:aws:iam::123456789012:role/app-role"},
			}))
			res, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{env}})
			if len(res.Quarantined) != 0 {
				t.Fatalf("quarantined = %+v, want the AWS managed Role accepted", res.Quarantined)
			}
			row, ok := rowsByID(w)["mr-role"]
			if !ok {
				t.Fatalf("rows = %+v, want mr-role projected", rowsByID(w))
			}
			if row.Kind != "Role" {
				t.Fatalf("Kind = %q, want Role", row.Kind)
			}
			if got := row.MetadataSummary["family"]; got != "crossplane" {
				t.Fatalf("family = %v, want crossplane", got)
			}
		})
	}
}

// TestProjectPlatformResourceKeepsRolesDeniedOutsideCrossplaneAWSGroups proves
// the exception is exactly group-qualified: "roles" outside an Upbound AWS
// provider group, and every other denied built-in resource inside one, stay
// quarantined as input_invalid.
func TestProjectPlatformResourceKeepsRolesDeniedOutsideCrossplaneAWSGroups(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		gvr  string
		kind string
	}{
		{"rbac roles", "rbac.authorization.k8s.io/v1/roles", "Role"},
		{"custom group roles", "custom.example.com/v1/roles", "Role"},
		{"bare aws.upbound.io roles", "aws.upbound.io/v1/roles", "Role"},
		{"bare aws.m.upbound.io roles", "aws.m.upbound.io/v1/roles", "Role"},
		{"empty prefix aws.upbound.io roles", ".aws.upbound.io/v1beta1/roles", "Role"},
		{"empty prefix aws.m.upbound.io roles", ".aws.m.upbound.io/v1beta1/roles", "Role"},
		{"uppercase prefix roles", "IAM.aws.upbound.io/v1beta1/roles", "Role"},
		{"look-alike suffix roles", "iam.aws.upbound.io.evil.example/v1beta1/roles", "Role"},
		{"upbound non-aws roles", "iam.gcp.upbound.io/v1beta1/roles", "Role"},
		{"aws group secrets", "iam.aws.upbound.io/v1/secrets", "Secret"},
		{"aws group rolebindings", "iam.aws.upbound.io/v1/rolebindings", "RoleBinding"},
		{"aws group clusterroles", "iam.aws.upbound.io/v1/clusterroles", "ClusterRole"},
		{"aws m group secrets", "iam.aws.m.upbound.io/v1/secrets", "Secret"},
		{"capitalized custom group roles", "custom.example.com/v1/Roles", "Role"},
		{"capitalized aws group roles", "iam.aws.upbound.io/v1beta1/Roles", "Role"},
		{"capitalized aws group secrets", "iam.aws.upbound.io/v1/Secrets", "Secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := platformEnvelope(t, "f-neg-"+tc.name, objectPayload("neg-"+tc.name, map[string]any{
				"family":                 "crossplane",
				"group_version_resource": tc.gvr,
				"kind":                   tc.kind,
			}))
			res, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{env}})
			if len(res.Quarantined) != 1 {
				t.Fatalf("quarantined = %+v, want 1 input_invalid quarantine for %s", res.Quarantined, tc.gvr)
			}
			q := res.Quarantined[0]
			if q.Classification != factschema.ClassificationInputInvalid || q.Field != "group_version_resource" {
				t.Fatalf("quarantine = %+v, want input_invalid on group_version_resource", q)
			}
			if len(rowsByID(w)) != 0 {
				t.Fatalf("denied GVR %s projected row: %+v", tc.gvr, rowsByID(w))
			}
		})
	}
}

func TestIsAllowedCrossplaneManagedResource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		group, resource string
		want            bool
	}{
		{"iam.aws.upbound.io", "roles", true},
		{"iam.aws.m.upbound.io", "roles", true},
		{"x.aws.upbound.io", "roles", true},
		{"aws.upbound.io", "roles", false},
		{"aws.m.upbound.io", "roles", false},
		{".aws.upbound.io", "roles", false},
		{".aws.m.upbound.io", "roles", false},
		{"IAM.aws.upbound.io", "roles", false},
		{"iam.AWS.upbound.io", "roles", false},
		{"iam.aws.upbound.io", "secrets", false},
		{"iam.aws.upbound.io", "rolebindings", false},
		{"iam.aws.upbound.io", "Roles", false},
		{"rbac.authorization.k8s.io", "roles", false},
		{"custom.example.com", "roles", false},
		{"core", "roles", false},
		{"", "roles", false},
	}
	for _, tc := range cases {
		if got := isAllowedCrossplaneManagedResource(tc.group, tc.resource); got != tc.want {
			t.Errorf("isAllowedCrossplaneManagedResource(%q, %q) = %v, want %v", tc.group, tc.resource, got, tc.want)
		}
	}
}
