// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// TestAWSRuntimeResourceRowFromPayloadPopulatesAMIAttribute proves the
// cloud-side decoder normalizes the AWS-observed "ami_id" field onto the
// shared "ami" comparison key for aws_ec2_instance resources.
func TestAWSRuntimeResourceRowFromPayloadPopulatesAMIAttribute(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
		"resource_id": "i-0123456789abcdef0",
		"resource_type": "aws_ec2_instance",
		"attributes": {"ami_id": "ami-000000000000000a"}
	}`)

	row, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:ec2", payload)
	if !ok {
		t.Fatalf("awsRuntimeResourceRowFromPayload() ok = false, want true")
	}
	want := map[string]string{"ami": "ami-000000000000000a"}
	if !reflect.DeepEqual(row.Attributes, want) {
		t.Fatalf("row.Attributes = %#v, want %#v", row.Attributes, want)
	}
}

// TestAWSRuntimeResourceRowFromPayloadPopulatesLambdaImageAndVersion proves
// the cloud-side decoder captures Lambda image_uri and version.
func TestAWSRuntimeResourceRowFromPayloadPopulatesLambdaImageAndVersion(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"arn": "arn:aws:lambda:us-east-1:123456789012:function:supply-chain-demo",
		"resource_id": "arn:aws:lambda:us-east-1:123456789012:function:supply-chain-demo",
		"resource_type": "lambda.function",
		"attributes": {
			"package_type": "Image",
			"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
			"resolved_image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo@sha256:aa",
			"version": "$LATEST"
		}
	}`)

	row, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:lambda", payload)
	if !ok {
		t.Fatalf("awsRuntimeResourceRowFromPayload() ok = false, want true")
	}
	want := map[string]string{
		"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
		"version":   "$LATEST",
	}
	if !reflect.DeepEqual(row.Attributes, want) {
		t.Fatalf("row.Attributes = %#v, want %#v", row.Attributes, want)
	}
}

// TestAWSRuntimeResourceRowFromPayloadPopulatesECSContainerImages proves the
// cloud-side decoder extracts ONLY the bounded image list off the ECS
// task-definition containers attribute, never environment or secrets.
func TestAWSRuntimeResourceRowFromPayloadPopulatesECSContainerImages(t *testing.T) {
	t.Parallel()

	const secretMarker = "TOTALLY-SECRET-VALUE"
	payload := []byte(`{
		"arn": "arn:aws:ecs:us-east-1:123456789012:task-definition/supply-chain-demo:1",
		"resource_id": "arn:aws:ecs:us-east-1:123456789012:task-definition/supply-chain-demo:1",
		"resource_type": "ecs.task_definition",
		"attributes": {
			"containers": [
				{
					"image": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
					"name": "supply-chain-demo",
					"essential": true,
					"environment": [{"name": "DATABASE_PASSWORD", "value": "` + secretMarker + `"}],
					"secrets": [{"name": "API_KEY", "value_from": "` + secretMarker + `"}]
				}
			],
			"cpu": "256",
			"memory": "512"
		}
	}`)

	row, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:ecs", payload)
	if !ok {
		t.Fatalf("awsRuntimeResourceRowFromPayload() ok = false, want true")
	}
	want := []string{"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest"}
	if !reflect.DeepEqual(row.ContainerImages, want) {
		t.Fatalf("row.ContainerImages = %#v, want %#v", row.ContainerImages, want)
	}
	if row.Attributes != nil {
		t.Fatalf("row.Attributes = %#v, want nil for ecs.task_definition (image comparison uses ContainerImages)", row.Attributes)
	}
	if strings.Contains(fmt.Sprintf("%#v", *row), secretMarker) {
		t.Fatalf("awsRuntimeResourceRowFromPayload() leaked a secret/environment value into the decoded ResourceRow")
	}
}

// TestAWSRuntimeResourceRowFromPayloadPopulatesLambdaFromProductionResourceType
// is the #5453 codex/owner P0 regression: the live AWS collector emits
// resource_type "aws_lambda_function" (catalog/compute.go), not the cassette's
// short-name "lambda.function". The observed decoder must accept the production
// string too, or Lambda image/version drift never fires outside the fixtures.
func TestAWSRuntimeResourceRowFromPayloadPopulatesLambdaFromProductionResourceType(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"arn": "arn:aws:lambda:us-east-1:123456789012:function:supply-chain-demo",
		"resource_id": "arn:aws:lambda:us-east-1:123456789012:function:supply-chain-demo",
		"resource_type": "aws_lambda_function",
		"attributes": {
			"package_type": "Image",
			"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
			"version": "$LATEST"
		}
	}`)

	row, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:lambda", payload)
	if !ok {
		t.Fatalf("awsRuntimeResourceRowFromPayload() ok = false, want true")
	}
	want := map[string]string{
		"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
		"version":   "$LATEST",
	}
	if !reflect.DeepEqual(row.Attributes, want) {
		t.Fatalf("row.Attributes = %#v, want %#v (production aws_lambda_function must decode)", row.Attributes, want)
	}
}

// TestAWSRuntimeResourceRowFromPayloadPopulatesECSFromProductionResourceType is
// the ECS half of the same #5453 P0: the live collector emits
// "aws_ecs_task_definition" (catalog/compute.go), not "ecs.task_definition".
func TestAWSRuntimeResourceRowFromPayloadPopulatesECSFromProductionResourceType(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"arn": "arn:aws:ecs:us-east-1:123456789012:task-definition/supply-chain-demo:1",
		"resource_id": "arn:aws:ecs:us-east-1:123456789012:task-definition/supply-chain-demo:1",
		"resource_type": "aws_ecs_task_definition",
		"attributes": {
			"containers": [
				{"image": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest", "name": "app"}
			]
		}
	}`)

	row, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:ecs", payload)
	if !ok {
		t.Fatalf("awsRuntimeResourceRowFromPayload() ok = false, want true")
	}
	want := []string{"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest"}
	if !reflect.DeepEqual(row.ContainerImages, want) {
		t.Fatalf("row.ContainerImages = %#v, want %#v (production aws_ecs_task_definition must decode)", row.ContainerImages, want)
	}
}

// TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredAMI proves the
// state-side decoder captures the Terraform-declared "ami" attribute.
func TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredAMI(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"address": "module.ecs.aws_instance.supply-chain-demo",
		"type": "aws_instance",
		"attributes": {
			"arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0",
			"instance_type": "t3.micro",
			"ami": "ami-0123456789abcdef0"
		}
	}`)

	row, ok, _ := awsRuntimeStateRowFromPayload("state_snapshot:s3:hash", "module.ecs.aws_instance.supply-chain-demo", payload)
	if !ok {
		t.Fatalf("awsRuntimeStateRowFromPayload() ok = false, want true")
	}
	want := map[string]string{"ami": "ami-0123456789abcdef0"}
	if !reflect.DeepEqual(row.Attributes, want) {
		t.Fatalf("row.Attributes = %#v, want %#v", row.Attributes, want)
	}
}

// TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredLambdaImageAndVersion
// proves the state-side decoder captures Terraform's declared image_uri and
// version attributes for aws_lambda_function.
func TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredLambdaImageAndVersion(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"address": "aws_lambda_function.supply-chain-demo",
		"type": "aws_lambda_function",
		"attributes": {
			"arn": "arn:aws:lambda:us-east-1:123456789012:function:supply-chain-demo",
			"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:v1",
			"version": "$LATEST"
		}
	}`)

	row, ok, _ := awsRuntimeStateRowFromPayload("state_snapshot:s3:hash", "aws_lambda_function.supply-chain-demo", payload)
	if !ok {
		t.Fatalf("awsRuntimeStateRowFromPayload() ok = false, want true")
	}
	want := map[string]string{
		"image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:v1",
		"version":   "$LATEST",
	}
	if !reflect.DeepEqual(row.Attributes, want) {
		t.Fatalf("row.Attributes = %#v, want %#v", row.Attributes, want)
	}
}

// TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredECSContainerImages is
// the mandatory security proof for the state-side decoder: container_definitions
// is a JSON-encoded STRING that can carry environment variables and secret
// ARNs; the decoder must extract ONLY the bounded image list.
func TestAWSRuntimeStateRowFromPayloadPopulatesDeclaredECSContainerImages(t *testing.T) {
	t.Parallel()

	const secretMarker = "TOTALLY-SECRET-VALUE"
	containerDefinitions := `[{"name":"app","image":"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:old",` +
		`"environment":[{"name":"SECRET","value":"` + secretMarker + `"}],` +
		`"secrets":[{"name":"API_KEY","valueFrom":"arn:aws:secretsmanager:us-east-1:123456789012:secret:x"}]}]`

	payload := []byte(`{
		"address": "module.ecs.aws_ecs_task_definition.supply-chain-demo",
		"type": "aws_ecs_task_definition",
		"attributes": {
			"arn": "arn:aws:ecs:us-east-1:123456789012:task-definition/supply-chain-demo:1",
			"family": "supply-chain-demo",
			"revision": 1,
			"container_definitions": ` + mustJSONString(containerDefinitions) + `
		}
	}`)

	row, ok, _ := awsRuntimeStateRowFromPayload("state_snapshot:s3:hash", "module.ecs.aws_ecs_task_definition.supply-chain-demo", payload)
	if !ok {
		t.Fatalf("awsRuntimeStateRowFromPayload() ok = false, want true")
	}
	want := []string{"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:old"}
	if !reflect.DeepEqual(row.ContainerImages, want) {
		t.Fatalf("row.ContainerImages = %#v, want %#v", row.ContainerImages, want)
	}
	if row.Attributes != nil {
		t.Fatalf("row.Attributes = %#v, want nil for aws_ecs_task_definition", row.Attributes)
	}
	rendered := fmt.Sprintf("%#v", *row)
	if strings.Contains(rendered, secretMarker) {
		t.Fatalf("awsRuntimeStateRowFromPayload() leaked a secret/environment value into the decoded ResourceRow")
	}
	if strings.Contains(rendered, "secretsmanager") {
		t.Fatalf("awsRuntimeStateRowFromPayload() leaked a secret ARN reference into the decoded ResourceRow")
	}
}

func mustJSONString(s string) string {
	encoded, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestAWSRuntimeLaunchTemplatePayloadDecodingAndEndToEndAMIRegression(t *testing.T) {
	t.Parallel()

	const ltARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0"
	cloudPayload := []byte(`{
		"arn": "` + ltARN + `",
		"resource_id": "lt-0123456789abcdef0",
		"resource_type": "aws_ec2_launch_template",
		"attributes": {
			"attributes": {
				"default_version_number": 2,
				"latest_version_number": 2,
				"ami_id": "ami-0old",
				"ami_creation_date": "2025-10-01T00:00:00Z",
				"ami_critical_cve_count": 3,
				"launch_template_versions": [
					{"version_number": 1, "ami_id": "ami-0new", "ami_creation_date": "2026-03-01T00:00:00Z", "ami_critical_cve_count": 0},
					{"version_number": 2, "ami_id": "ami-0old", "ami_creation_date": "2025-10-01T00:00:00Z", "ami_critical_cve_count": 3}
				]
			}
		}
	}`)
	cloudRow, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:ec2", cloudPayload)
	if !ok {
		t.Fatal("awsRuntimeResourceRowFromPayload(launch_template) ok = false, want true")
	}
	if cloudRow.ResourceID != "lt-0123456789abcdef0" ||
		cloudRow.Attributes["default_version_number"] != "2" ||
		cloudRow.Attributes["latest_version_number"] != "2" ||
		cloudRow.Attributes["ami_id"] != "ami-0old" ||
		cloudRow.Attributes["ami_creation_date"] != "2025-10-01T00:00:00Z" ||
		cloudRow.Attributes["ami_critical_cve_count"] != "3" ||
		cloudRow.Attributes["launch_template_versions"] == "" {
		t.Fatalf("unexpected launch template cloudRow = %+v", cloudRow)
	}

	statePayload := []byte(`{
		"address": "module.web.aws_launch_template.app",
		"type": "aws_launch_template",
		"attributes": {
			"arn": "` + ltARN + `",
			"id": "lt-0123456789abcdef0",
			"git_repo_url": "https://github.com/example-org/infra-web"
		}
	}`)
	stateRow, ok, _ := awsRuntimeStateRowFromPayload("state_snapshot:s3:hash", "module.web.aws_launch_template.app", statePayload)
	if !ok {
		t.Fatal("awsRuntimeStateRowFromPayload(aws_launch_template) ok = false, want true")
	}
	if stateRow.ResourceID != "lt-0123456789abcdef0" || stateRow.Attributes["git_repo_url"] != "https://github.com/example-org/infra-web" {
		t.Fatalf("unexpected launch template stateRow = %+v", stateRow)
	}

	configRow := &cloudruntime.ResourceRow{
		Address:      "module.web.aws_launch_template.app",
		ResourceType: "aws_launch_template",
		ScopeID:      "repo:infra-web",
		Attributes:   configRowAttributesFromAnchor(tfstatebackend.CommitAnchor{RepoID: "repo-infra-web"}),
	}
	in, matched := cloudruntime.ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(cloudruntime.AddressedRow{
		ARN:          ltARN,
		ResourceType: "aws_ec2_launch_template",
		Cloud:        cloudRow,
		State:        stateRow,
		Config:       configRow,
	})
	if !matched {
		t.Fatal("ExtractLaunchTemplateAMIRegressionInputFromAddressedRow() matched = false, want true")
	}
	finding := cloudruntime.DetectLaunchTemplateAMIRegression(in)
	if finding.Status != cloudruntime.AMIRegressionStatusRegression ||
		finding.Reason != cloudruntime.AMIRegressionReasonOlderCreationDateAndHigherCVEs ||
		finding.OwnershipStatus != cloudruntime.AMIRegressionOwnershipVerified ||
		finding.LinkedGitRepo != "https://github.com/example-org/infra-web" ||
		finding.LinkedGitRepoID != "repo-infra-web" {
		t.Fatalf("end-to-end launch template finding = %+v, want verified regression with repo links", finding)
	}
}

func TestAWSRuntimeLaunchTemplateMalformedVersionsAttrFailsClosed(t *testing.T) {
	t.Parallel()

	const ltARN = "arn:aws:ec2:us-east-1:123456789012:launch-template/lt-malformed"
	cases := []struct {
		name        string
		versionsRaw string
		wantEncoded string
	}{
		{name: "json object preserved", versionsRaw: `{"version_number":1}`, wantEncoded: `{"version_number":1}`},
		{name: "json number preserved", versionsRaw: `42`, wantEncoded: `42`},
		{name: "json bool preserved", versionsRaw: `true`, wantEncoded: `true`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := []byte(`{
				"arn": "` + ltARN + `",
				"resource_id": "lt-malformed",
				"resource_type": "aws_ec2_launch_template",
				"attributes": {
					"default_version_number": 2,
					"latest_version_number": 2,
					"launch_template_versions": ` + tc.versionsRaw + `
				}
			}`)
			cloudRow, ok := awsRuntimeResourceRowFromPayload("aws:123456789012:us-east-1:ec2", payload)
			if !ok {
				t.Fatal("awsRuntimeResourceRowFromPayload() ok = false, want true")
			}
			if got := cloudRow.Attributes["launch_template_versions"]; got != tc.wantEncoded {
				t.Fatalf("launch_template_versions = %q, want %q", got, tc.wantEncoded)
			}
			in, matched := cloudruntime.ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(cloudruntime.AddressedRow{
				ARN:          ltARN,
				ResourceType: "aws_ec2_launch_template",
				Cloud:        cloudRow,
			})
			if !matched {
				t.Fatal("ExtractLaunchTemplateAMIRegressionInputFromAddressedRow() matched = false, want true")
			}
			finding := cloudruntime.DetectLaunchTemplateAMIRegression(in)
			if finding.Status != cloudruntime.AMIRegressionStatusAmbiguous || finding.AmbiguityReason != "invalid_versions_json" {
				t.Fatalf("finding = %+v, want status=%s ambiguity_reason=invalid_versions_json", finding, cloudruntime.AMIRegressionStatusAmbiguous)
			}
		})
	}
}
