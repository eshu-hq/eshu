// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import "testing"

func TestClassifyOrphanedCloudResource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cloud  *ResourceRow
		state  *ResourceRow
		config *ResourceRow
		want   FindingKind
	}{
		{
			name:  "positive_cloud_without_state",
			cloud: &ResourceRow{ARN: "arn:aws:lambda:us-east-1:123456789012:function:worker"},
			want:  FindingKindOrphanedCloudResource,
		},
		{
			name:   "negative_cloud_with_state",
			cloud:  &ResourceRow{ARN: "arn:aws:lambda:us-east-1:123456789012:function:worker"},
			state:  &ResourceRow{ARN: "arn:aws:lambda:us-east-1:123456789012:function:worker"},
			config: &ResourceRow{ARN: "arn:aws:lambda:us-east-1:123456789012:function:worker"},
			want:   "",
		},
		{
			name:  "ambiguous_state_without_cloud_is_not_runtime_drift",
			state: &ResourceRow{ARN: "arn:aws:lambda:us-east-1:123456789012:function:worker"},
			want:  "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Classify(tc.cloud, tc.state, tc.config)
			if got != tc.want {
				t.Fatalf("Classify() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClassifyUnmanagedCloudResource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cloud  *ResourceRow
		state  *ResourceRow
		config *ResourceRow
		want   FindingKind
	}{
		{
			name:  "positive_cloud_and_state_without_config",
			cloud: &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			state: &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			want:  FindingKindUnmanagedCloudResource,
		},
		{
			name:   "negative_cloud_state_and_config_converge",
			cloud:  &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			state:  &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			config: &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			want:   "",
		},
		{
			name:  "ambiguous_cloud_without_state_prefers_orphan",
			cloud: &ResourceRow{ARN: "arn:aws:ecs:us-east-1:123456789012:service/prod/api"},
			want:  FindingKindOrphanedCloudResource,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Classify(tc.cloud, tc.state, tc.config)
			if got != tc.want {
				t.Fatalf("Classify() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClassifyExternalModuleBackedResources(t *testing.T) {
	t.Parallel()

	rdsARN := "arn:aws:rds:us-east-1:123456789012:db:cluster-inst-0"
	ec2ARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
	bucketARN := "arn:aws:s3:::orphaned-module-bucket"

	cases := []struct {
		name   string
		cloud  *ResourceRow
		state  *ResourceRow
		config *ResourceRow
		want   FindingKind
	}{
		{
			name:  "positive_external_registry_module_on_config_does_not_classify_unmanaged",
			cloud: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance"},
			state: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance", Address: "module.db_cluster.aws_rds_cluster_instance.this[0]"},
			config: &ResourceRow{
				Address:      "module.db_cluster",
				ResourceType: "aws_rds_cluster_instance",
				ModuleBacking: &ModuleBacking{
					ModuleAddress:  "module.db_cluster",
					ModuleSource:   "registry.example/org/rds-cluster/aws",
					Classification: "external_registry",
					ModuleUID:      "mod-db-cluster",
				},
			},
			want: "",
		},
		{
			name:  "positive_external_registry_module_on_state_without_config_row_does_not_classify_unmanaged",
			cloud: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance"},
			state: &ResourceRow{
				ARN:          rdsARN,
				ResourceType: "aws_rds_cluster_instance",
				Address:      "module.db_cluster.aws_rds_cluster_instance.this[0]",
				ModuleBacking: &ModuleBacking{
					ModuleAddress:  "module.db_cluster",
					ModuleSource:   "registry.example/org/rds-cluster/aws",
					Classification: "external_registry",
				},
			},
			want: "",
		},
		{
			name:  "positive_external_module_still_detects_allowlisted_value_drift",
			cloud: &ResourceRow{ARN: ec2ARN, ResourceType: "aws_instance", Attributes: map[string]string{"ami": "ami-observed"}},
			state: &ResourceRow{ARN: ec2ARN, ResourceType: "aws_instance", Address: "module.compute.aws_instance.this[0]", Attributes: map[string]string{"ami": "ami-declared"}},
			config: &ResourceRow{
				Address:      "module.compute",
				ResourceType: "aws_instance",
				ModuleBacking: &ModuleBacking{
					ModuleAddress:  "module.compute",
					ModuleSource:   "registry.example/org/ec2/aws",
					Classification: "external_registry",
				},
			},
			want: FindingKindImageVersionDrift,
		},
		{
			name:  "positive_cross_repo_indexed_git_module_resource",
			cloud: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance"},
			state: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance", Address: "module.rds.aws_rds_cluster_instance.this[0]"},
			config: &ResourceRow{
				Address:      "aws_rds_cluster_instance.this",
				ResourceType: "aws_rds_cluster_instance",
				ScopeID:      "repository:tf-rds",
				ModuleBacking: &ModuleBacking{
					ModuleAddress:          "module.rds",
					ModuleSource:           "git::https://github.com/org/tf-rds.git//modules/cluster?ref=v1.0",
					Classification:         "external_git",
					ResolvedResourceRepoID: "tf-rds",
				},
			},
			want: "",
		},
		{
			name:  "negative_removed_module_call_still_unmanaged",
			cloud: &ResourceRow{ARN: bucketARN, ResourceType: "aws_s3_bucket"},
			state: &ResourceRow{ARN: bucketARN, ResourceType: "aws_s3_bucket", Address: "module.deleted_mod.aws_s3_bucket.x"},
			want:  FindingKindUnmanagedCloudResource,
		},
		{
			name:  "negative_no_state_and_no_module_block_still_orphaned",
			cloud: &ResourceRow{ARN: bucketARN, ResourceType: "aws_s3_bucket"},
			want:  FindingKindOrphanedCloudResource,
		},
		{
			name:  "ambiguous_module_backing_fails_closed_as_ambiguous",
			cloud: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance"},
			state: &ResourceRow{ARN: rdsARN, ResourceType: "aws_rds_cluster_instance", Address: "module.db_cluster.aws_rds_cluster_instance.this[0]"},
			config: &ResourceRow{
				Address: "module.db_cluster",
				ModuleBacking: &ModuleBacking{
					ModuleAddress: "module.db_cluster",
					Ambiguous:     true,
				},
			},
			want: FindingKindAmbiguousCloudResource,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(tc.cloud, tc.state, tc.config); got != tc.want {
				t.Fatalf("Classify() = %q, want %q", got, tc.want)
			}
		})
	}
}
