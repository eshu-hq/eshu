// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	tfresource "github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource"
	"github.com/eshu-hq/eshu-sdk/terraformschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func fixtureSchemaDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "tests", "fixtures", "schemas")
}

func TestTerraformSchemaDirOverrideLoadsFixtureSchemas(t *testing.T) {
	useTerraformSchemaDirForTest(t, fixtureSchemaDir(t))

	load, err := terraformSchemaRegistry()
	if err != nil {
		t.Fatalf("terraformSchemaRegistry() error = %v", err)
	}
	if !load.registry.HasResourceType("hashicorp/aws", 0, "aws_wafv2_web_acl") {
		t.Fatal("override registry is missing aws_wafv2_web_acl from the fixture schema")
	}
}

func TestTerraformSchemaDirOverrideLoadsMultiProviderDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "multi-provider-schema.json")
	content := []byte(`{
  "format_version": "1.0",
  "provider_schemas": {
    "registry.terraform.io/hashicorp/google": {
      "resource_schemas": {
        "google_storage_bucket": {"block": {"attributes": {"name": {"type": "string"}}}}
      }
    },
    "registry.terraform.io/hashicorp/aws": {
      "resource_schemas": {
        "aws_s3_bucket": {"block": {"attributes": {"bucket": {"type": "string"}}}}
      }
    }
  }
}`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
	useTerraformSchemaDirForTest(t, dir)

	envelopes := []facts.Envelope{rawTerraformEnvelope("storage.tf", `resource "aws_s3_bucket" "logs" {
  bucket = "logs-bucket"
}

resource "google_storage_bucket" "assets" {
  name = "assets-bucket"
}`)}
	catalog := []CatalogEntry{
		{RepoID: "repo-logs", Aliases: []string{"logs-bucket"}},
		{RepoID: "repo-assets", Aliases: []string{"assets-bucket"}},
	}
	got := discoveredCandidates(discoverEvidence(t, envelopes, catalog))
	sort.Strings(got)
	if want := []string{"repo-assets=assets-bucket", "repo-logs=logs-bucket"}; strings.Join(got, ";") != strings.Join(want, ";") {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestDiscoverEvidenceIncludesSchemaDrivenTerraformEvidence(t *testing.T) {
	useTerraformSchemaDirForTest(t, fixtureSchemaDir(t))

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content": `resource "aws_wafv2_web_acl" "edge" {
  name  = "prod-waf-acl"
  scope = "REGIONAL"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-edge", Aliases: []string{"prod-waf-acl"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len(evidence) = %d, want 1", len(evidence))
	}
	if got, want := evidence[0].EvidenceKind, EvidenceKind("TERRAFORM_WAFV2_WEB_ACL"); got != want {
		t.Fatalf("EvidenceKind = %q, want %q", got, want)
	}
	if got, want := evidence[0].TargetRepoID, "repo-edge"; got != want {
		t.Fatalf("TargetRepoID = %q, want %q", got, want)
	}
	if got, want := evidence[0].Details["schema_driven"], true; got != want {
		t.Fatalf("schema_driven detail = %#v, want %#v", got, want)
	}
}

func TestDiscoverEvidenceSchemaDrivenFallbackUsesResourceName(t *testing.T) {
	useTerraformSchemaDirForTest(t, fixtureSchemaDir(t))

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "service.tf",
				"content": `resource "aws_apprunner_service" "my-api-service" {
  auto_deployments_enabled = true
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-api", Aliases: []string{"my-api-service"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len(evidence) = %d, want 1", len(evidence))
	}
	if got, want := evidence[0].Details["identity_key"], "resource_name"; got != want {
		t.Fatalf("identity_key = %#v, want %#v", got, want)
	}
}

func TestDiscoverEvidenceSchemaDrivenSkipsGenericResourceName(t *testing.T) {
	useTerraformSchemaDirForTest(t, fixtureSchemaDir(t))

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "network.tf",
				"content": `resource "aws_vpc" "main" {
  cidr_block = "10.0.0.0/16"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-network", Aliases: []string{"main"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0", len(evidence))
	}
}

func TestDiscoverEvidenceIncludesTypedPagerDutyTerraformEvidence(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "pagerduty.tf",
				"content": `resource "pagerduty_service" "checkout" {
  name = "checkout-service"
}

resource "pagerduty_escalation_policy" "checkout" {
  name = "checkout-escalation"
}

resource "pagerduty_team" "checkout" {
  name = "checkout-team"
}

resource "pagerduty_service_integration" "checkout" {
  name    = "checkout-events"
  service = pagerduty_service.checkout.id
}

resource "pagerduty_event_orchestration" "checkout" {
  name = "checkout-orchestration"
}

resource "pagerduty_webhook_subscription" "checkout-webhook" {
  type   = "webhook_subscription"
  active = true
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-service", Aliases: []string{"checkout-service"}},
		{RepoID: "repo-escalation", Aliases: []string{"checkout-escalation"}},
		{RepoID: "repo-team", Aliases: []string{"checkout-team"}},
		{RepoID: "repo-integration", Aliases: []string{"checkout-events"}},
		{RepoID: "repo-orchestration", Aliases: []string{"checkout-orchestration"}},
		{RepoID: "repo-webhook", Aliases: []string{"checkout-webhook"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	expected := map[EvidenceKind]struct {
		targetRepoID    string
		resourceType    string
		identityKey     string
		resourceService string
		category        string
	}{
		EvidenceKind("TERRAFORM_PAGERDUTY_SERVICE"): {
			targetRepoID: "repo-service", resourceType: "pagerduty_service", identityKey: "name",
			resourceService: "pagerduty_service", category: "monitoring",
		},
		EvidenceKind("TERRAFORM_PAGERDUTY_ESCALATION_POLICY"): {
			targetRepoID: "repo-escalation", resourceType: "pagerduty_escalation_policy", identityKey: "name",
			resourceService: "pagerduty_escalation_policy", category: "monitoring",
		},
		EvidenceKind("TERRAFORM_PAGERDUTY_TEAM"): {
			targetRepoID: "repo-team", resourceType: "pagerduty_team", identityKey: "name",
			resourceService: "pagerduty_team", category: "monitoring",
		},
		EvidenceKind("TERRAFORM_PAGERDUTY_SERVICE_INTEGRATION"): {
			targetRepoID: "repo-integration", resourceType: "pagerduty_service_integration", identityKey: "name",
			resourceService: "pagerduty_service_integration", category: "monitoring",
		},
		EvidenceKind("TERRAFORM_PAGERDUTY_EVENT_ORCHESTRATION"): {
			targetRepoID: "repo-orchestration", resourceType: "pagerduty_event_orchestration", identityKey: "name",
			resourceService: "pagerduty_event_orchestration", category: "monitoring",
		},
		EvidenceKind("TERRAFORM_PAGERDUTY_WEBHOOK_SUBSCRIPTION"): {
			targetRepoID: "repo-webhook", resourceType: "pagerduty_webhook_subscription", identityKey: "resource_name",
			resourceService: "pagerduty_webhook_subscription", category: "monitoring",
		},
	}
	if len(evidence) != len(expected) {
		t.Fatalf("len(evidence) = %d, want %d: %#v", len(evidence), len(expected), evidence)
	}

	for kind, want := range expected {
		got := evidenceFactByKind(t, evidence, kind)
		if got.TargetRepoID != want.targetRepoID {
			t.Fatalf("%s TargetRepoID = %q, want %q", kind, got.TargetRepoID, want.targetRepoID)
		}
		if got.RelationshipType != RelProvisionsDependencyFor {
			t.Fatalf("%s RelationshipType = %q, want %q", kind, got.RelationshipType, RelProvisionsDependencyFor)
		}
		if got.Details["resource_type"] != want.resourceType {
			t.Fatalf("%s resource_type = %#v, want %q", kind, got.Details["resource_type"], want.resourceType)
		}
		if got.Details["identity_key"] != want.identityKey {
			t.Fatalf("%s identity_key = %#v, want %q", kind, got.Details["identity_key"], want.identityKey)
		}
		if got.Details["resource_service"] != want.resourceService {
			t.Fatalf("%s resource_service = %#v, want %q", kind, got.Details["resource_service"], want.resourceService)
		}
		if got.Details["category"] != want.category {
			t.Fatalf("%s category = %#v, want %q", kind, got.Details["category"], want.category)
		}
	}
}

func TestDiscoverEvidencePagerDutyDoesNotUseSensitiveIdentityAttributes(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "pagerduty.tf",
				"content": `resource "pagerduty_service_integration" "main" {
  integration_key = "pd-secret-routing-key"
  service         = pagerduty_service.checkout.id
}

resource "pagerduty_team_membership" "main" {
  team_id = "PTEAM123"
  user_id = "PUSER456"
}`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-secret", Aliases: []string{"pd-secret-routing-key"}},
		{RepoID: "repo-user", Aliases: []string{"PUSER456"}},
		{RepoID: "repo-team", Aliases: []string{"PTEAM123"}},
	}

	evidence := discoverEvidence(t, envelopes, catalog)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0 so sensitive PagerDuty attributes stay out of candidates: %#v", len(evidence), evidence)
	}
}

func TestTerraformSchemaMissingOverrideDirFailsClosed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexistent-schemas")
	useTerraformSchemaDirForTest(t, missing)
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{wafv2Envelope()}, wafv2Catalog())
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0: an override that does not load must not fall back to the embedded bundles: %#v", len(evidence), evidence)
	}
	if got := stats.TerraformSchema.LoadFailures; got != 1 {
		t.Fatalf("TerraformSchema.LoadFailures = %d, want 1", got)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, `"level":"ERROR"`) || !strings.Contains(logged, "nonexistent-schemas") {
		t.Fatalf("expected structured ERROR log naming the override dir, got %q", logged)
	}
	if _, err := terraformSchemaRegistry(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("terraformSchemaRegistry() error = %v, want wrapped fs.ErrNotExist", err)
	}
}

func TestTerraformSchemaMalformedOverrideDirFailsClosed(t *testing.T) {
	dir := t.TempDir()
	brokenPath := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(brokenPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", brokenPath, err)
	}
	useTerraformSchemaDirForTest(t, dir)
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{wafv2Envelope()}, wafv2Catalog())
	if len(evidence) != 0 || stats.TerraformSchema.LoadFailures != 1 {
		t.Fatalf("evidence = %d, LoadFailures = %d, want 0 and 1 for a corrupt override", len(evidence), stats.TerraformSchema.LoadFailures)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "broken.json") || !strings.Contains(logged, `"level":"ERROR"`) {
		t.Fatalf("expected structured ERROR log mentioning broken.json, got %q", logged)
	}
}

func TestTerraformSchemaEmbeddedRegistryWhenOverrideUnset(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{wafv2Envelope()}, wafv2Catalog())
	if len(evidence) != 1 || evidence[0].TargetRepoID != "repo-edge" {
		t.Fatalf("evidence = %#v, want one repo-edge fact from the embedded bundles", evidence)
	}
	if got := evidence[0].Details["schema_resolution_mode"]; got != "union_fallback" {
		t.Fatalf("schema_resolution_mode = %#v, want union_fallback for an unpinned provider", got)
	}
	if got := evidence[0].Details["schema_bundle_versions"]; got != "5.100.0,6.75.0" {
		t.Fatalf("schema_bundle_versions = %#v, want both AWS bundle versions", got)
	}
	if stats.TerraformSchema.UnionFallback != 1 || stats.TerraformSchema.LoadFailures != 0 {
		t.Fatalf("TerraformSchema stats = %#v, want one union fallback and no load failure", stats.TerraformSchema)
	}
}

func TestTerraformSchemaConcurrentColdStartLoadsOnce(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			evidence := discoverEvidence(t, []facts.Envelope{wafv2Envelope()}, wafv2Catalog())
			if len(evidence) != 1 || evidence[0].TargetRepoID != "repo-edge" {
				errs <- "missing expected embedded schema evidence"
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
	if got := terraformSchemaLoadCount.Load(); got != 1 {
		t.Fatalf("schema registry loaded %d times across %d concurrent cold-start callers, want 1", got, workers)
	}
}

func wafv2Envelope() facts.Envelope {
	return rawTerraformEnvelope("main.tf", `resource "aws_wafv2_web_acl" "edge" {
  name  = "prod-waf-acl"
  scope = "REGIONAL"
}`)
}

func wafv2Catalog() []CatalogEntry {
	return []CatalogEntry{{RepoID: "repo-edge", Aliases: []string{"prod-waf-acl"}}}
}

func evidenceFactByKind(t *testing.T, evidence []EvidenceFact, kind EvidenceKind) EvidenceFact {
	t.Helper()
	for _, fact := range evidence {
		if fact.EvidenceKind == kind {
			return fact
		}
	}
	t.Fatalf("missing evidence kind %q in %#v", kind, evidence)
	return EvidenceFact{}
}

// resetTerraformSchemaRegistryForTest drops the cached registry load so the
// next lookup reads ESHU_TERRAFORM_SCHEMA_DIR again, and registers the same
// reset as cleanup so later tests never inherit an override.
func resetTerraformSchemaRegistryForTest(t *testing.T) {
	t.Helper()
	reset := func() {
		terraformSchemaLoadMu.Lock()
		defer terraformSchemaLoadMu.Unlock()
		terraformSchemaCache.Store(nil)
		terraformSchemaLoadCount.Store(0)
	}
	reset()
	t.Cleanup(reset)
}

// useTerraformSchemaDirForTest points the registry at dir (or the embedded
// bundles when dir is "") for the rest of the test.
func useTerraformSchemaDirForTest(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(terraformschema.SchemaDirEnv, dir)
	resetTerraformSchemaRegistryForTest(t)
}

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
	evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-right=right-queue" {
		t.Fatalf("candidates = %v, want only repo-right=right-queue", got)
	}
}

func TestTerraformSchemaReadsCRLFContent(t *testing.T) {
	content := "resource \"aws_sqs_queue\" \"jobs\" {\r\n  name = \"crlf-queue\"\r\n}\r\n"
	catalog := []CatalogEntry{{RepoID: "repo-crlf", Aliases: []string{"crlf-queue"}}}
	evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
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
		evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope(path, content)}, catalog)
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
	evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope("queue.tf", content)}, catalog)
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
		evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope(path, jsonContent)}, catalog)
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

// TestTerraformSchemaMemoMatchesRegistryResolve pins the memoized lookup to
// the registry's own answer for every resolution mode, on the first call and
// on repeat calls (including concurrent ones) that may be served from memory.
func TestTerraformSchemaMemoMatchesRegistryResolve(t *testing.T) {
	resetTerraformSchemaRegistryForTest(t)
	load, err := terraformSchemaRegistry()
	if err != nil {
		t.Fatalf("terraformSchemaRegistry() error = %v", err)
	}

	cases := []struct {
		name, source string
		major        int
		resourceType string
		wantMode     terraformschema.ResolutionMode
	}{
		{"exact v5", "hashicorp/aws", 5, "aws_opsworks_application", terraformschema.ResolutionExact},
		{"absent in v6", "hashicorp/aws", 6, "aws_opsworks_application", terraformschema.ResolutionNotFound},
		{"union", "hashicorp/aws", 0, "aws_opsworks_application", terraformschema.ResolutionUnionFallback},
		{"v6 only", "hashicorp/aws", 6, "aws_appsync_api", terraformschema.ResolutionExact},
		{"bare source", "aws", 0, "aws_sqs_queue", terraformschema.ResolutionUnionFallback},
		{"unknown type", "hashicorp/aws", 5, "aws_not_a_resource", terraformschema.ResolutionNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, wantErr := load.registry.Resolve(tc.source, tc.major, tc.resourceType)
			if want.Mode != tc.wantMode {
				t.Fatalf("registry mode = %q, want %q (fixture drifted)", want.Mode, tc.wantMode)
			}
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for range 3 {
						got, gotErr := load.resolve(tc.source, tc.major, tc.resourceType)
						if !reflect.DeepEqual(got, want) || (gotErr == nil) != (wantErr == nil) {
							t.Errorf("resolve() = (%+v, %v), want (%+v, %v)", got, gotErr, want, wantErr)
						}
					}
				}()
			}
			wg.Wait()
		})
	}
}

func pinnedAWSConfig(constraint, resourceType, name string) string {
	header := ""
	if constraint != "" {
		header = `terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "` + constraint + `" }
  }
}

`
	}
	return header + `resource "` + resourceType + `" "app" {
  name = "` + name + `"
}
`
}

func TestTerraformSchemaResolvesAWSMultiMajorCoexistence(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	tests := []struct {
		name         string
		constraint   string
		resourceType string
		wantMode     string
		wantVersions string
	}{
		{name: "v5-only type on pinned v5", constraint: "~> 5.0", resourceType: "aws_opsworks_application", wantMode: "exact", wantVersions: "5.100.0"},
		{name: "v5-only type on pinned v6", constraint: "~> 6.0", resourceType: "aws_opsworks_application", wantMode: "not_found"},
		{name: "v5-only type unpinned", resourceType: "aws_opsworks_application", wantMode: "union_fallback", wantVersions: "5.100.0"},
		{name: "v6-only type on pinned v6", constraint: "~> 6.0", resourceType: "aws_appsync_api", wantMode: "exact", wantVersions: "6.75.0"},
		{name: "v6-only type on pinned v5", constraint: "~> 5.0", resourceType: "aws_appsync_api", wantMode: "not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			envelope := rawTerraformEnvelope("app.tf", pinnedAWSConfig(tc.constraint, tc.resourceType, "billing-app"))
			catalog := []CatalogEntry{{RepoID: "repo-billing", Aliases: []string{"billing-app"}}}
			evidence, stats := discoverEvidenceWithStats(t, []facts.Envelope{envelope}, catalog)

			if tc.wantMode == "not_found" {
				if len(evidence) != 0 || stats.TerraformSchema.NotFound != 1 {
					t.Fatalf("evidence = %#v, NotFound = %d, want none and 1: sibling majors are never borrowed", evidence, stats.TerraformSchema.NotFound)
				}
				return
			}
			if len(evidence) != 1 {
				t.Fatalf("len(evidence) = %d, want 1: %#v", len(evidence), evidence)
			}
			details := evidence[0].Details
			if got := details["schema_resolution_mode"]; got != tc.wantMode {
				t.Fatalf("schema_resolution_mode = %#v, want %q", got, tc.wantMode)
			}
			if got := details["schema_bundle_versions"]; got != tc.wantVersions {
				t.Fatalf("schema_bundle_versions = %#v, want %q", got, tc.wantVersions)
			}
			if got := details["schema_provider_source"]; got != "hashicorp/aws" {
				t.Fatalf("schema_provider_source = %#v, want hashicorp/aws", got)
			}
			if got := details["identity_key"]; got != "name" {
				t.Fatalf("identity_key = %#v, want name", got)
			}
		})
	}
}

func TestTerraformSchemaNeverUsesSensitiveOrWriteOnlyIdentity(t *testing.T) {
	dir := t.TempDir()
	schema := `{
  "format_version": "1.0",
  "provider_schemas": {
    "registry.terraform.io/acme/acme": {
      "resource_schemas": {
        "acme_secret": {"block": {"attributes": {
          "name":         {"type": "string", "write_only": true},
          "secret_name":  {"type": "string", "sensitive": true},
          "display_name": {"type": "string"}
        }}},
        "acme_token": {"block": {"attributes": {
          "name":       {"type": "string", "sensitive": true},
          "token_name": {"type": "string", "write_only": true}
        }}}
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "acme.json"), []byte(schema), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	useTerraformSchemaDirForTest(t, dir)

	content := `resource "acme_secret" "vault" {
  name         = "leak-write-only"
  secret_name  = "leak-sensitive"
  display_name = "secret-ui"
}

resource "acme_token" "main" {
  name       = "leak-token"
  token_name = "leak-token-name"
}`
	catalog := []CatalogEntry{
		{RepoID: "repo-wo", Aliases: []string{"leak-write-only"}},
		{RepoID: "repo-sensitive", Aliases: []string{"leak-sensitive"}},
		{RepoID: "repo-token", Aliases: []string{"leak-token"}},
		{RepoID: "repo-token-name", Aliases: []string{"leak-token-name"}},
		{RepoID: "repo-ui", Aliases: []string{"secret-ui"}},
	}
	evidence := discoverEvidence(t, []facts.Envelope{rawTerraformEnvelope("secrets.tf", content)}, catalog)
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-ui=secret-ui" {
		t.Fatalf("candidates = %v, want only the non-redacted display_name repo-ui=secret-ui", got)
	}
	if got := evidence[0].Details["identity_key"]; got != "display_name" {
		t.Fatalf("identity_key = %#v, want display_name", got)
	}
}

func TestTerraformSchemaRelationshipGuardsRedactedIdentityKeys(t *testing.T) {
	t.Parallel()

	res := terraformParsedResource{Type: "acme_widget", Name: "widget-svc", Literals: map[string]string{"name": "leaked", "label": "kept"}}
	for _, tc := range []struct {
		name     string
		resolved terraformschema.ResolvedSchema
		want     string
	}{
		{name: "sensitive path", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"name"}, SensitivePaths: []string{"name"}}, want: "widget-svc"},
		{name: "write-only path", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"name"}, WriteOnlyPaths: []string{"name"}}, want: "widget-svc"},
		{name: "sensitive attribute flag", resolved: terraformschema.ResolvedSchema{
			IdentityKeys: []string{"name"},
			Attributes:   map[string]terraformschema.AttributeSchema{"name": {Sensitive: true}},
		}, want: "widget-svc"},
		{name: "clean identity", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"label"}}, want: "kept"},
	} {
		rel, ok := terraformSchemaRelationship(res, tc.resolved)
		if !ok || rel.CandidateName != tc.want {
			t.Fatalf("%s: candidate = %q (ok=%v), want %q", tc.name, rel.CandidateName, ok, tc.want)
		}
	}
}

func TestTerraformSchemaStructuredAndRawFactsAgree(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	raw := rawTerraformEnvelope("queues.tf", `terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}

resource "aws_sqs_queue" "jobs" {
  name = "jobs-queue"
}

resource "kubernetes_deployment" "web-frontend" {
  metadata {
    name = "${var.env}-web"
  }
}`)
	structured := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "queues.tf",
		"parsed_file_data": map[string]any{
			"terraform_resources": []any{
				map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "jobs-queue"}},
				map[string]any{"resource_type": "kubernetes_deployment", "resource_name": "web-frontend", "unknown_attributes": []any{"metadata.name"}},
			},
			"terraform_blocks": []any{map[string]any{
				"required_provider_sources":  "aws=hashicorp/aws",
				"required_provider_versions": map[string]any{"aws": "~> 5.0"},
			}},
		},
	}}
	catalog := []CatalogEntry{
		{RepoID: "repo-jobs", Aliases: []string{"jobs-queue"}},
		{RepoID: "repo-web", Aliases: []string{"web-frontend"}},
	}
	rawEvidence := discoverEvidence(t, []facts.Envelope{raw}, catalog)
	structuredEvidence := discoverEvidence(t, []facts.Envelope{structured}, catalog)
	if len(rawEvidence) != 2 {
		t.Fatalf("len(raw evidence) = %d, want 2: %#v", len(rawEvidence), rawEvidence)
	}
	if !reflect.DeepEqual(rawEvidence, structuredEvidence) {
		t.Fatalf("raw = %#v\nstructured = %#v\nwant identical evidence from both inputs", rawEvidence, structuredEvidence)
	}
}

func TestTerraformSchemaSkipsRawParseWhenParsedResourcesPresent(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	envelope := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "main.tf",
		"content": `resource "aws_sqs_queue" "jobs" {
  name = "raw-only-queue"
}`,
		"parsed_file_data": map[string]any{"terraform_resources": []any{
			map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "parsed-queue"}},
		}},
	}}
	catalog := []CatalogEntry{
		{RepoID: "repo-raw", Aliases: []string{"raw-only-queue"}},
		{RepoID: "repo-parsed", Aliases: []string{"parsed-queue"}},
	}
	if got := discoveredCandidates(discoverEvidence(t, []facts.Envelope{envelope}, catalog)); len(got) != 1 || got[0] != "repo-parsed=parsed-queue" {
		t.Fatalf("candidates = %v, want only repo-parsed=parsed-queue from terraform_resources", got)
	}
}

func TestTerraformSchemaCountsRawParseErrors(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	_, stats := DiscoverEvidenceWithStats([]facts.Envelope{rawTerraformEnvelope("broken.tf", `resource "aws_sqs_queue" "x" {`)}, nil)
	if got := stats.TerraformSchema.ParseErrors; got != 0 {
		t.Fatalf("TerraformSchema.ParseErrors = %d, want 0 after raw HCL parse retirement", got)
	}
}

func TestTerraformSchemaStructuredLockPinDiffersFromRawUnion(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	raw := rawTerraformEnvelope("queues.tf", `terraform {
  required_providers {
    aws = { source = "hashicorp/aws" }
  }
}

resource "aws_sqs_queue" "jobs" {
  name = "jobs-queue"
}`)
	structured := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "queues.tf",
		"parsed_file_data": map[string]any{
			"terraform_resources": []any{
				map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "jobs-queue"}},
			},
			"terraform_blocks": []any{map[string]any{
				"required_provider_sources": "aws=hashicorp/aws",
			}},
			"terraform_lock_providers": []any{
				map[string]any{"source": "registry.terraform.io/hashicorp/aws", "version": "5.100.0"},
			},
		},
	}}
	catalog := []CatalogEntry{{RepoID: "repo-jobs", Aliases: []string{"jobs-queue"}}}

	rawEv := discoverEvidence(t, []facts.Envelope{raw}, catalog)
	structEv := discoverEvidence(t, []facts.Envelope{structured}, catalog)
	if len(rawEv) != 1 || len(structEv) != 1 {
		t.Fatalf("len(raw)=%d len(structured)=%d, want 1 each", len(rawEv), len(structEv))
	}
	if got := toDetailsString(rawEv[0].Details["schema_resolution_mode"]); got != "union_fallback" {
		t.Fatalf("raw schema_resolution_mode = %q, want union_fallback", got)
	}
	if got := toDetailsString(structEv[0].Details["schema_resolution_mode"]); got != "exact" {
		t.Fatalf("structured schema_resolution_mode = %q, want exact", got)
	}
	if got := toDetailsString(structEv[0].Details["schema_bundle_versions"]); len(got) < 2 || got[:2] != "5." {
		t.Fatalf("structured schema_bundle_versions = %q, want 5.x bundle", got)
	}
}

func TestClassifyResourceCategory(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		resourceType string
		want         string
	}{
		{name: "compute lambda", resourceType: "aws_lambda_function", want: "compute"},
		{name: "compute ecs", resourceType: "aws_ecs_service", want: "compute"},
		{name: "compute appautoscaling", resourceType: "aws_appautoscaling_target", want: "compute"},
		{name: "compute launch template", resourceType: "aws_launch_template", want: "compute"},
		{name: "storage s3", resourceType: "aws_s3_bucket", want: "storage"},
		{name: "storage ebs", resourceType: "aws_ebs_volume", want: "storage"},
		{name: "storage datasync", resourceType: "aws_datasync_location_s3", want: "storage"},
		{name: "storage transfer", resourceType: "aws_transfer_server", want: "storage"},
		{name: "data rds", resourceType: "aws_rds_cluster", want: "data"},
		{name: "data dms", resourceType: "aws_dms_endpoint", want: "data"},
		{name: "data docdb", resourceType: "aws_docdb_cluster", want: "data"},
		{name: "networking route53", resourceType: "aws_route53_record", want: "networking"},
		{name: "networking api gateway", resourceType: "aws_api_gateway_resource", want: "networking"},
		{name: "networking subnet plural", resourceType: "aws_subnets", want: "networking"},
		{name: "networking route table plural", resourceType: "aws_route_tables", want: "networking"},
		{name: "networking eip", resourceType: "aws_eip", want: "networking"},
		{name: "networking peering", resourceType: "aws_vpc_peering_connection_accepter", want: "networking"},
		{name: "networking gateway", resourceType: "aws_internet_gateway", want: "networking"},
		{name: "networking acl", resourceType: "aws_network_acl_rule", want: "networking"},
		{name: "messaging sqs", resourceType: "aws_sqs_queue", want: "messaging"},
		{name: "messaging ses", resourceType: "aws_ses_domain_identity", want: "messaging"},
		{name: "security iam", resourceType: "aws_iam_role", want: "security"},
		{name: "security ssoadmin", resourceType: "aws_ssoadmin_permission_set", want: "security"},
		{name: "cicd codebuild", resourceType: "aws_codebuild_project", want: "cicd"},
		{name: "monitoring cloudwatch", resourceType: "aws_cloudwatch_metric_alarm", want: "monitoring"},
		{name: "cloudwatch event prefers longest prefix", resourceType: "aws_cloudwatch_event_rule", want: "messaging"},
		{name: "governance cloudformation", resourceType: "aws_cloudformation_stack", want: "governance"},
		{name: "governance caller identity", resourceType: "aws_caller_identity", want: "governance"},
		{name: "unknown defaults infrastructure", resourceType: "aws_unknown_thing", want: "infrastructure"},
		{name: "security wafv2", resourceType: "aws_wafv2_web_acl", want: "security"},
		{name: "data neptune", resourceType: "aws_neptune_cluster", want: "data"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tfresource.ClassifyResourceCategory(tc.resourceType); got != tc.want {
				t.Fatalf("ClassifyResourceCategory(%q) = %q, want %q", tc.resourceType, got, tc.want)
			}
		})
	}
}

func TestClassifyResourceService(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		resourceType string
		want         string
	}{
		{name: "iam policy document", resourceType: "aws_iam_policy_document", want: "iam"},
		{name: "cloudwatch event", resourceType: "aws_cloudwatch_event_rule", want: "cloudwatch_event"},
		{name: "api gateway", resourceType: "aws_api_gateway_resource", want: "api_gateway"},
		{name: "api gateway v2", resourceType: "aws_apigatewayv2_api", want: "apigatewayv2"},
		{name: "vpc peering", resourceType: "aws_vpc_peering_connection_accepter", want: "vpc_peering_connection"},
		{name: "caller identity", resourceType: "aws_caller_identity", want: "caller_identity"},
		{name: "unknown falls back to first service token", resourceType: "aws_custom_service_widget", want: "custom"},
		{name: "invalid", resourceType: "aws", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tfresource.ClassifyResourceService(tc.resourceType); got != tc.want {
				t.Fatalf("ClassifyResourceService(%q) = %q, want %q", tc.resourceType, got, tc.want)
			}
		})
	}
}

func TestClassifyPagerDutyResourceTypesAsMonitoring(t *testing.T) {
	t.Parallel()

	tests := []struct {
		resourceType string
		wantService  string
		wantCategory string
	}{
		{resourceType: "pagerduty_service", wantService: "pagerduty_service", wantCategory: "monitoring"},
		{resourceType: "pagerduty_escalation_policy", wantService: "pagerduty_escalation_policy", wantCategory: "monitoring"},
		{resourceType: "pagerduty_team", wantService: "pagerduty_team", wantCategory: "monitoring"},
		{resourceType: "pagerduty_team_membership", wantService: "pagerduty_team_membership", wantCategory: "monitoring"},
		{resourceType: "pagerduty_service_integration", wantService: "pagerduty_service_integration", wantCategory: "monitoring"},
		{resourceType: "pagerduty_event_orchestration", wantService: "pagerduty_event_orchestration", wantCategory: "monitoring"},
		{resourceType: "pagerduty_event_orchestration_router", wantService: "pagerduty_event_orchestration_router", wantCategory: "monitoring"},
		{resourceType: "pagerduty_service_dependency", wantService: "pagerduty_service_dependency", wantCategory: "monitoring"},
		{resourceType: "pagerduty_webhook_subscription", wantService: "pagerduty_webhook_subscription", wantCategory: "monitoring"},
		{resourceType: "pagerduty_business_service", wantService: "pagerduty_business_service", wantCategory: "monitoring"},
		{resourceType: "pagerduty_slack_connection", wantService: "pagerduty_slack_connection", wantCategory: "monitoring"},
		{resourceType: "pagerduty_jira_cloud_account_mapping_rule", wantService: "pagerduty_jira_cloud_account_mapping_rule", wantCategory: "monitoring"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.resourceType, func(t *testing.T) {
			t.Parallel()
			if got := tfresource.ClassifyResourceService(tc.resourceType); got != tc.wantService {
				t.Fatalf("ClassifyResourceService(%q) = %q, want %q", tc.resourceType, got, tc.wantService)
			}
			if got := tfresource.ClassifyResourceCategory(tc.resourceType); got != tc.wantCategory {
				t.Fatalf("ClassifyResourceCategory(%q) = %q, want %q", tc.resourceType, got, tc.wantCategory)
			}
		})
	}
}

func TestPagerDutyOverridesDoNotReclassifyGenericServiceResources(t *testing.T) {
	t.Parallel()

	tests := []struct {
		resourceType string
		wantService  string
		wantCategory string
	}{
		{resourceType: "kubernetes_service", wantService: "service", wantCategory: "networking"},
		{resourceType: "aws_ecs_service", wantService: "ecs", wantCategory: "compute"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.resourceType, func(t *testing.T) {
			t.Parallel()
			if got := tfresource.ClassifyResourceService(tc.resourceType); got != tc.wantService {
				t.Fatalf("ClassifyResourceService(%q) = %q, want %q", tc.resourceType, got, tc.wantService)
			}
			if got := tfresource.ClassifyResourceCategory(tc.resourceType); got != tc.wantCategory {
				t.Fatalf("ClassifyResourceCategory(%q) = %q, want %q", tc.resourceType, got, tc.wantCategory)
			}
		})
	}
}

func TestClassifyCommonAWSResourceTypesAvoidsGenericInfrastructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		resourceType string
		wantService  string
		wantCategory string
	}{
		{resourceType: "aws_account_alternate_contact", wantService: "account", wantCategory: "governance"},
		{resourceType: "aws_ami", wantService: "ami", wantCategory: "compute"},
		{resourceType: "aws_appconfig_application", wantService: "appconfig", wantCategory: "governance"},
		{resourceType: "aws_athena_workgroup", wantService: "athena", wantCategory: "data"},
		{resourceType: "aws_availability_zones", wantService: "availability_zones", wantCategory: "governance"},
		{resourceType: "aws_bedrock_guardrail", wantService: "bedrock", wantCategory: "compute"},
		{resourceType: "aws_canonical_user_id", wantService: "canonical_user_id", wantCategory: "governance"},
		{resourceType: "aws_ce_cost_allocation_tag", wantService: "ce", wantCategory: "governance"},
		{resourceType: "aws_codestarnotifications_notification_rule", wantService: "codestarnotifications", wantCategory: "cicd"},
		{resourceType: "aws_default_network_acl", wantService: "default_network_acl", wantCategory: "networking"},
		{resourceType: "aws_default_route_table", wantService: "default_route_table", wantCategory: "networking"},
		{resourceType: "aws_default_security_group", wantService: "default_security_group", wantCategory: "networking"},
		{resourceType: "aws_default_vpc", wantService: "default_vpc", wantCategory: "networking"},
		{resourceType: "aws_detective_graph", wantService: "detective", wantCategory: "security"},
		{resourceType: "aws_dlm_lifecycle_policy", wantService: "dlm", wantCategory: "storage"},
		{resourceType: "aws_egress_only_internet_gateway", wantService: "egress_only_internet_gateway", wantCategory: "networking"},
		{resourceType: "aws_flow_log", wantService: "flow_log", wantCategory: "monitoring"},
		{resourceType: "aws_glue_catalog_database", wantService: "glue", wantCategory: "data"},
		{resourceType: "aws_identitystore_group", wantService: "identitystore", wantCategory: "security"},
		{resourceType: "aws_instances", wantService: "instances", wantCategory: "compute"},
		{resourceType: "aws_key_pair", wantService: "key_pair", wantCategory: "security"},
		{resourceType: "aws_lakeformation_permissions", wantService: "lakeformation", wantCategory: "data"},
		{resourceType: "aws_macie2_account", wantService: "macie2", wantCategory: "security"},
		{resourceType: "aws_network_acls", wantService: "network_acls", wantCategory: "networking"},
		{resourceType: "aws_osis_pipeline", wantService: "osis", wantCategory: "data"},
		{resourceType: "aws_outposts_outpost", wantService: "outposts", wantCategory: "compute"},
		{resourceType: "aws_partition", wantService: "partition", wantCategory: "governance"},
		{resourceType: "aws_quicksight_folder", wantService: "quicksight", wantCategory: "data"},
		{resourceType: "aws_redshiftserverless_namespace", wantService: "redshiftserverless", wantCategory: "data"},
		{resourceType: "aws_regions", wantService: "regions", wantCategory: "governance"},
		{resourceType: "aws_security_groups", wantService: "security_groups", wantCategory: "networking"},
		{resourceType: "aws_securityhub_account", wantService: "securityhub", wantCategory: "security"},
		{resourceType: "aws_vpcs", wantService: "vpcs", wantCategory: "networking"},
		{resourceType: "aws_volume_attachment", wantService: "volume", wantCategory: "storage"},
		{resourceType: "aws_wafregional_web_acl_association", wantService: "wafregional", wantCategory: "security"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.resourceType, func(t *testing.T) {
			t.Parallel()
			if got := tfresource.ClassifyResourceService(tc.resourceType); got != tc.wantService {
				t.Fatalf("ClassifyResourceService(%q) = %q, want %q", tc.resourceType, got, tc.wantService)
			}
			if got := tfresource.ClassifyResourceCategory(tc.resourceType); got != tc.wantCategory {
				t.Fatalf("ClassifyResourceCategory(%q) = %q, want %q", tc.resourceType, got, tc.wantCategory)
			}
		})
	}
}

// TestParserContractClassificationParityAgainstEmbeddedSchemas proves P2.1:
// every single resource type packaged in EmbeddedSchemasFS() classifies cleanly
// through github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource with a
// closed category vocabulary, non-empty service family for every
// provider-prefixed resource type, and deterministic case-insensitive behavior.
func TestParserContractClassificationParityAgainstEmbeddedSchemas(t *testing.T) {
	t.Parallel()

	allowedCategories := map[string]struct{}{
		"compute":        {},
		"storage":        {},
		"data":           {},
		"networking":     {},
		"messaging":      {},
		"security":       {},
		"cicd":           {},
		"monitoring":     {},
		"governance":     {},
		"infrastructure": {},
	}

	fsys := terraformschema.EmbeddedSchemasFS()
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatalf("ReadDir(EmbeddedSchemasFS) error = %v", err)
	}

	var schemaFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json.gz") {
			schemaFiles = append(schemaFiles, entry.Name())
		}
	}
	sort.Strings(schemaFiles)
	if len(schemaFiles) == 0 {
		t.Fatal("EmbeddedSchemasFS() contains zero .json.gz schemas")
	}

	totalResources := 0
	nonGenericCount := 0
	seenCategories := make(map[string]int)
	for _, name := range schemaFiles {
		info, err := terraformschema.LoadProviderSchemaFromFS(fsys, name)
		if err != nil {
			t.Fatalf("LoadProviderSchemaFromFS(%q) error = %v", name, err)
		}
		if info == nil {
			continue
		}
		for resourceType := range info.ResourceTypes {
			totalResources++
			cat := tfresource.ClassifyResourceCategory(resourceType)
			svc := tfresource.ClassifyResourceService(resourceType)
			if _, ok := allowedCategories[cat]; !ok {
				t.Errorf("%s (%s): unexpected category %q", resourceType, name, cat)
			}
			if strings.Contains(resourceType, "_") && svc == "" {
				t.Errorf("%s (%s): empty service classification", resourceType, name)
			}
			if gotUpperCat := tfresource.ClassifyResourceCategory(strings.ToUpper(resourceType)); gotUpperCat != cat {
				t.Errorf("%s: case-insensitivity mismatch for category: %q vs %q", resourceType, gotUpperCat, cat)
			}
			if gotUpperSvc := tfresource.ClassifyResourceService(strings.ToUpper(resourceType)); gotUpperSvc != svc {
				t.Errorf("%s: case-insensitivity mismatch for service: %q vs %q", resourceType, gotUpperSvc, svc)
			}
			seenCategories[cat]++
			if cat != "infrastructure" {
				nonGenericCount++
			}
		}
	}

	if totalResources == 0 {
		t.Fatal("embedded provider schemas yielded 0 resource types")
	}
	if nonGenericCount == 0 {
		t.Fatal("parsercontract classified 0 embedded resources into specific categories")
	}
	for cat := range allowedCategories {
		if seenCategories[cat] == 0 {
			t.Errorf("expected at least one embedded resource classified as %q, got 0", cat)
		}
	}
	t.Logf("P2.1 verified %d schema files, %d total resource types (%d specific, %d infrastructure fallback)",
		len(schemaFiles), totalResources, nonGenericCount, seenCategories["infrastructure"])
}
