// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestParserCapturesCognitoLambdaConfigReferences(t *testing.T) {
	t.Parallel()

	body := `resource "aws_cognito_user_pool" "pool" {
  name = "users"
  lambda_config {
    user_migration       = module.user_migration_lambda.arn
    pre_sign_up          = aws_lambda_function.pre_sign_up.arn
    post_confirmation    = "${module.post_confirm.arn}"
    pre_authentication   = "arn:aws:lambda:us-east-1:123456789012:function:static"
    define_auth_challenge = lookup(var.fns, "define")
    custom_message       = module.fns[0].arn
    custom_email_sender {
      lambda_arn     = module.email_sender.arn
      lambda_version = "V1_0"
    }
  }
}
`
	filePath := writeHCLTestFile(t, "main.tf", body)
	got, err := Parse(filePath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	pool := namedItemForTest(t, bucketForTest(t, got, "terraform_resources"), "aws_cognito_user_pool.pool")

	refs, ok := pool["attribute_references"].(map[string]any)
	if !ok {
		t.Fatalf("attribute_references = %T (%#v), want map[string]any", pool["attribute_references"], pool["attribute_references"])
	}
	want := map[string]string{
		"lambda_config.user_migration":                 "module.user_migration_lambda.arn",
		"lambda_config.pre_sign_up":                    "aws_lambda_function.pre_sign_up.arn",
		"lambda_config.post_confirmation":              "module.post_confirm.arn",
		"lambda_config.custom_message":                 "module.fns[0].arn",
		"lambda_config.custom_email_sender.lambda_arn": "module.email_sender.arn",
	}
	if len(refs) != len(want) {
		t.Fatalf("attribute_references = %#v, want exactly %#v", refs, want)
	}
	for path, ref := range want {
		if refs[path] != ref {
			t.Fatalf("attribute_references[%q] = %#v, want %q", path, refs[path], ref)
		}
	}

	// Drift semantics stay intact: literals stay known, references stay unknown.
	known, _ := pool["attributes"].(map[string]any)
	if known["lambda_config.pre_authentication"] != "arn:aws:lambda:us-east-1:123456789012:function:static" ||
		known["lambda_config.custom_email_sender.lambda_version"] != "V1_0" || known["name"] != "users" {
		t.Fatalf("attributes = %#v, want literal drift values unchanged", known)
	}
	unknown, _ := pool["unknown_attributes"].([]string)
	for _, path := range []string{"lambda_config.user_migration", "lambda_config.define_auth_challenge", "lambda_config.custom_email_sender.lambda_arn"} {
		if !slices.Contains(unknown, path) {
			t.Fatalf("unknown_attributes = %v, want %q kept for drift no-signal", unknown, path)
		}
	}
}

func TestParserOmitsAttributeReferencesForOtherResources(t *testing.T) {
	t.Parallel()

	body := `resource "aws_lambda_permission" "allow" {
  function_name = aws_lambda_function.fn.function_name
}
resource "aws_cognito_user_pool" "plain" {
  name = "plain"
}
`
	filePath := writeHCLTestFile(t, "main.tf", body)
	got, err := Parse(filePath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	resources := bucketForTest(t, got, "terraform_resources")
	for _, name := range []string{"aws_lambda_permission.allow", "aws_cognito_user_pool.plain"} {
		if refs, ok := namedItemForTest(t, resources, name)["attribute_references"]; ok {
			t.Fatalf("%s attribute_references = %#v, want absent", name, refs)
		}
	}
}
