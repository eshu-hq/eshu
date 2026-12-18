// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory_test

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
)

func TestExtractAllowlistedCloudResourceAttributesStripsSecretsTagsAndEnvVars(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		resourceType string
		raw          map[string]any
		want         map[string]any
	}{
		{
			name:         "lambda keeps allowlisted fields and drops secrets env tags",
			resourceType: "aws_lambda_function",
			raw: map[string]any{
				"runtime":      "  nodejs26.x ",
				"package_type": "Zip",
				"image_uri":    "123456789012.dkr.ecr.us-east-1.amazonaws.com/app:v1",
				"vpc_config": map[string]any{
					"vpc_id":             "vpc-12345",
					"security_group_ids": []string{"sg-1"},
				},
				"environment": map[string]any{
					"DATABASE_PASSWORD": "super-secret-value",
					"API_KEY":           "tok_live_secret",
				},
				"tags":         map[string]any{"owner": "team", "secret_tag": "do-not-persist"},
				"role_arn":     "arn:aws:iam::123456789012:role/lambda-exec",
				"kms_key_arn":  "arn:aws:kms:us-east-1:123456789012:key/abc",
				"handler":      "index.handler",
				"user_data":    "#!/bin/bash export TOKEN=abc",
				"secret_token": "raw-secret",
			},
			want: map[string]any{
				"runtime":      "nodejs26.x",
				"package_type": "Zip",
				"vpc_id":       "vpc-12345",
				"image_uri":    "123456789012.dkr.ecr.us-east-1.amazonaws.com/app:v1",
			},
		},
		{
			name:         "rds keeps engine engine_version vpc_id multi_az",
			resourceType: "aws_rds_db_instance",
			raw: map[string]any{
				"engine":          "postgres",
				"engine_version":  "16.4",
				"vpc_id":          "vpc-rds",
				"multi_az":        true,
				"master_password": "secret",
				"tags":            map[string]any{"env": "prod"},
			},
			want: map[string]any{
				"engine":         "postgres",
				"engine_version": "16.4",
				"vpc_id":         "vpc-rds",
				"multi_az":       true,
			},
		},
		{
			name:         "s3 derives block_public_access_all and encryption",
			resourceType: "aws_s3_bucket",
			raw: map[string]any{
				"versioning_status":             "Enabled",
				"block_public_acls":             true,
				"ignore_public_acls":            true,
				"block_public_policy":           true,
				"restrict_public_buckets":       true,
				"default_encryption_algorithms": []any{"AES256", "aws:kms"},
				"bucket_policy":                 `{"Statement":[]}`,
				"tags":                          map[string]any{"pii": "true"},
			},
			want: map[string]any{
				"versioning_status":       "Enabled",
				"block_public_access_all": true,
				"encryption":              "AES256,aws:kms",
			},
		},
		{
			name:         "ecs service keeps cluster_arn launch_type task_definition_arn",
			resourceType: "aws_ecs_service",
			raw: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/web:4",
				"environment":         map[string]any{"SECRET": "value"},
			},
			want: map[string]any{
				"cluster_arn":         "arn:aws:ecs:us-east-1:123:cluster/prod",
				"launch_type":         "FARGATE",
				"task_definition_arn": "arn:aws:ecs:us-east-1:123:task-definition/web:4",
			},
		},
		{
			name:         "ec2 instance keeps allowlisted metadata and drops user_data/secrets",
			resourceType: "aws_ec2_instance",
			raw: map[string]any{
				"instance_type": "m6i.large",
				"vpc_id":        "vpc-ec2",
				"ami_id":        "ami-123",
				"subnet_id":     "subnet-456",
				"user_data":     "secret-bootstrap",
				"tags":          map[string]any{"Name": "secret-host"},
			},
			want: map[string]any{
				"instance_type": "m6i.large",
				"vpc_id":        "vpc-ec2",
				"ami_id":        "ami-123",
				"subnet_id":     "subnet-456",
			},
		},
		{
			name:         "unknown resource type returns nil",
			resourceType: "aws_secretsmanager_secret",
			raw: map[string]any{
				"secret_string": "must-never-persist",
				"runtime":       "nodejs26.x",
			},
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := cloudinventory.ExtractAllowlistedCloudResourceAttributes(tc.resourceType, tc.raw)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExtractAllowlistedCloudResourceAttributes(%q) = %#v, want %#v", tc.resourceType, got, tc.want)
			}
			for key := range got {
				if !cloudinventory.IsAllowlistedCloudResourceAttributeKey(key) {
					t.Errorf("extracted key %q is not registered in IsAllowlistedCloudResourceAttributeKey", key)
				}
			}
		})
	}
}

func TestAllowlistedCloudResourceAttributeKeyMetadata(t *testing.T) {
	t.Parallel()

	if !cloudinventory.IsAllowlistedCloudResourceAttributeKey("runtime") {
		t.Fatal("expected runtime to be allowlisted")
	}
	if cloudinventory.IsAllowlistedCloudResourceAttributeKey("environment") {
		t.Fatal("environment must never be allowlisted")
	}
	if cloudinventory.IsAllowlistedCloudResourceAttributeKey("tags") {
		t.Fatal("tags must never be allowlisted")
	}
	if !cloudinventory.IsAllowlistedCloudResourceBoolAttributeKey("multi_az") {
		t.Fatal("expected multi_az to be boolean")
	}
	if !cloudinventory.IsAllowlistedCloudResourceBoolAttributeKey("block_public_access_all") {
		t.Fatal("expected block_public_access_all to be boolean")
	}
	if cloudinventory.IsAllowlistedCloudResourceBoolAttributeKey("runtime") {
		t.Fatal("runtime must not be boolean")
	}
	if len(cloudinventory.AllowlistedCloudResourceResourceTypes()) == 0 {
		t.Fatal("expected non-empty allowlisted resource types")
	}
	if len(cloudinventory.AllowlistedCloudResourceAttributeKeys()) == 0 {
		t.Fatal("expected non-empty allowlisted attribute keys")
	}
}
