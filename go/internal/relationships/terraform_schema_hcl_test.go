// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// These regressions (issue #13418) drive only DiscoverEvidence over raw
// content facts, so they describe the observable contract of the hcl/v2
// resource walk that replaced the regex block and value scan.

func rawTerraformEnvelope(path, content string) facts.Envelope {
	return facts.Envelope{
		ScopeID: "repo-infra",
		Payload: map[string]any{"relative_path": path, "content": content},
	}
}

func discoveredCandidates(evidence []EvidenceFact) []string {
	out := make([]string, 0, len(evidence))
	for _, fact := range evidence {
		out = append(out, fact.TargetRepoID+"="+toDetailsString(fact.Details["matched_value"]))
	}
	return out
}

func TestTerraformSchemaIgnoresCommentedOutIdentity(t *testing.T) {
	content := `resource "aws_sqs_queue" "jobs" {
  # name = "wrong-hash"
  // name = "wrong-slash"
  /* name = "wrong-block" */
  name = "right-queue"
}`
	catalog := []CatalogEntry{
		{RepoID: "repo-wrong-hash", Aliases: []string{"wrong-hash"}},
		{RepoID: "repo-wrong-slash", Aliases: []string{"wrong-slash"}},
		{RepoID: "repo-wrong-block", Aliases: []string{"wrong-block"}},
		{RepoID: "repo-right", Aliases: []string{"right-queue"}},
	}
	evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-right=right-queue" {
		t.Fatalf("candidates = %v, want only repo-right=right-queue", got)
	}
}

func TestTerraformSchemaReadsCRLFContent(t *testing.T) {
	content := "resource \"aws_sqs_queue\" \"jobs\" {\r\n  name = \"crlf-queue\"\r\n}\r\n"
	catalog := []CatalogEntry{{RepoID: "repo-crlf", Aliases: []string{"crlf-queue"}}}
	evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-crlf=crlf-queue" {
		t.Fatalf("candidates = %v, want repo-crlf=crlf-queue", got)
	}
	if got := evidence[0].Details["identity_key"]; got != "name" {
		t.Fatalf("identity_key = %#v, want name", got)
	}
}

func TestTerraformSchemaReadsOpenTofuAndJSONConfiguration(t *testing.T) {
	native := `resource "aws_sqs_queue" "jobs" {
  name = "tofu-queue"
}`
	jsonContent := `{
  "//": "name = \"wrong-comment\"",
  "resource": {
    "aws_sqs_queue": {
      "jobs": {"//": "generated", "name": "tofu-queue"}
    }
  }
}`
	for path, content := range map[string]string{
		"queue.tofu":      native,
		"queue.tf.json":   jsonContent,
		"queue.tofu.json": jsonContent,
	} {
		catalog := []CatalogEntry{
			{RepoID: "repo-queue", Aliases: []string{"tofu-queue"}},
			{RepoID: "repo-comment", Aliases: []string{"wrong-comment"}},
		}
		evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope(path, content)}, catalog)
		if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-queue=tofu-queue" {
			t.Fatalf("%s: candidates = %v, want only repo-queue=tofu-queue", path, got)
		}
		if got := evidence[0].EvidenceKind; got != EvidenceKind("TERRAFORM_SQS_QUEUE") {
			t.Fatalf("%s: EvidenceKind = %q, want TERRAFORM_SQS_QUEUE", path, got)
		}
	}
}

func TestTerraformSchemaTreatsInterpolatedIdentityAsDynamic(t *testing.T) {
	content := `resource "aws_sqs_queue" "payments-api" {
  name = "${var.env}-api"
}

resource "aws_sqs_queue" "main" {
  name = "${var.env}-worker"
}`
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-api"}},
		{RepoID: "repo-worker", Aliases: []string{"worker"}},
	}
	evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
	for _, fact := range evidence {
		if value := toDetailsString(fact.Details["matched_value"]); strings.Contains(value, "${") {
			t.Fatalf("matched_value = %q, want no interpolated template used as identity: %v", value, discoveredCandidates(evidence))
		}
	}
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-payments=payments-api" {
		t.Fatalf("candidates = %v, want only the non-generic resource-name fallback repo-payments=payments-api", got)
	}
	if got := evidence[0].Details["identity_key"]; got != "resource_name" {
		t.Fatalf("identity_key = %#v, want resource_name", got)
	}
	if got, want := evidence[0].Confidence, DefaultConfidenceRegistry.TerraformResourceNameFallbackWeight(); got != want {
		t.Fatalf("Confidence = %v, want resource-name fallback weight %v", got, want)
	}
}

func TestTerraformSchemaTreatsJSONFunctionTemplateAsDynamic(t *testing.T) {
	jsonContent := `{
  "resource": {
    "aws_sqs_queue": {
      "payments-api": {
        "name": "${upper(\"payments\")}"
      },
      "main": {
        "name": "${jsonencode({\"queue\": \"worker\"})}"
      }
    }
  }
}`
	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-api"}},
		{RepoID: "repo-worker", Aliases: []string{"worker"}},
	}
	for _, path := range []string{"queue.tf.json", "queue.tofu.json"} {
		evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope(path, jsonContent)}, catalog)
		for _, fact := range evidence {
			if value := toDetailsString(fact.Details["matched_value"]); strings.Contains(value, "${") {
				t.Fatalf("%s: matched_value = %q, want no JSON template expression used as identity: %v", path, value, discoveredCandidates(evidence))
			}
		}
		if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-payments=payments-api" {
			t.Fatalf("%s: candidates = %v, want only non-generic fallback repo-payments=payments-api", path, got)
		}
		if got := evidence[0].Details["identity_key"]; got != "resource_name" {
			t.Fatalf("%s: identity_key = %#v, want resource_name", path, got)
		}
	}
}
