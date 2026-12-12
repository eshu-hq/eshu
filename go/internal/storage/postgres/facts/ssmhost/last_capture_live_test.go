// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

const (
	captureScope        = "aws-ssm://222222222222/us-east-1"
	captureRetiredScope = "aws-ssm://333333333333/us-east-1"
	captureOne          = "2026-12-07T00:00:00Z"
	captureTwo          = "2026-12-07T01:00:00Z"
)

type captureFact struct {
	id, scope, generation, instance, kind, capture, name string
	tombstone                                            bool
}

func (f captureFact) payload(t *testing.T) string {
	t.Helper()
	payload := map[string]any{
		"partition": "aws", "account_id": "222222222222", "region": "us-east-1",
		"instance_id": f.instance, "resource_type": "AWS::EC2::Instance", "schema_version": "1.0.0",
	}
	if f.kind == cloud.SSMHostApplicationFactKind {
		payload["source_type"] = "AWS:Application"
		payload["capture_time"] = f.capture
		payload["name"] = f.name
		payload["version"] = "1.0.0"
	} else {
		payload["source_type"] = "describe_instance_information"
		payload["observation_time"] = f.capture
		payload["platform_name"] = "Amazon Linux"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", f.id, err)
	}
	return string(raw)
}

// captureFixture is one scope history: g0 < g1 < never-activated and failed
// attempts < g2 (active), plus a retired scope with no active generation.
func captureFixture() []captureFact {
	app := func(id, generation, instance, capture, name string) captureFact {
		return captureFact{
			id: id, scope: captureScope, generation: generation, instance: instance,
			kind: cloud.SSMHostApplicationFactKind, capture: capture, name: name,
		}
	}
	platform := func(id, generation, instance, capture string) captureFact {
		return captureFact{
			id: id, scope: captureScope, generation: generation, instance: instance,
			kind: cloud.SSMHostPlatformFactKind, capture: capture,
		}
	}
	tombstoned := app("tomb-g2", "g2", "i-tombstoned", captureTwo, "openssl")
	tombstoned.tombstone = true
	retired := app("retired-g1", "r1", "i-retired", captureOne, "openssl")
	retired.scope = captureRetiredScope
	return []captureFact{
		// Silent in the active generation.
		app("silent-g1", "g1", "i-silent", captureOne, "openssl"),
		platform("silent-plat-g1", "g1", "i-silent", captureOne),
		// Silent for two generations.
		app("deep-g0", "g0", "i-deep", captureOne, "openssl"),
		// Newer complete capture: replaces, never merges.
		app("newer-old-openssl", "g1", "i-newer", captureOne, "openssl"),
		app("newer-old-log4j", "g1", "i-newer", captureOne, "log4j"),
		app("newer-g2-openssl", "g2", "i-newer", captureTwo, "openssl"),
		// Incoherent newer capture does not replace a complete one.
		app("partial-g1", "g1", "i-partial", captureOne, "openssl"),
		app("partial-g2-a", "g2", "i-partial", captureOne, "openssl"),
		app("partial-g2-b", "g2", "i-partial", captureTwo, "curl"),
		// Never a complete capture.
		app("only-partial-g1", "g1", "i-only-partial", "", "openssl"),
		app("only-partial-g2-a", "g2", "i-only-partial", captureOne, "openssl"),
		app("only-partial-g2-b", "g2", "i-only-partial", captureTwo, "curl"),
		tombstoned,
		app("never-pending", "g-pending", "i-never", captureOne, "openssl"),
		app("never-failed", "g-failed", "i-never", captureOne, "openssl"),
		// Unchanged capture: the collector re-emits only the platform row.
		app("suppressed-g1", "g1", "i-suppressed", captureOne, "openssl"),
		platform("suppressed-plat-g1", "g1", "i-suppressed", captureOne),
		platform("suppressed-plat-g2", "g2", "i-suppressed", captureTwo),
		retired,
	}
}

func seedCaptureFixture(ctx context.Context, t *testing.T, database *sql.DB) {
	t.Helper()
	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	for _, scopeID := range []string{captureScope, captureRetiredScope} {
		mustExec("insert scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'aws_ssm', 'aws-ssm', $1, 'collector-aws-cloud', $1, now(), now(), 'active', '{}'::jsonb)`,
			scopeID)
	}
	base := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	for i, generation := range []struct {
		scope, id, status string
		activated         bool
	}{
		{captureScope, "g0", "superseded", true},
		{captureScope, "g1", "superseded", true},
		{captureScope, "g-pending", "superseded", false},
		{captureScope, "g-failed", "failed", false},
		{captureScope, "g2", "active", true},
		{captureRetiredScope, "r1", "superseded", true},
	} {
		at := base.Add(time.Duration(i) * time.Minute)
		var activatedAt any
		if generation.activated {
			activatedAt = at
		}
		mustExec("insert generation "+generation.id, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, $4, $5, '{}'::jsonb)`,
			generation.id, generation.scope, at, generation.status, activatedAt)
	}
	mustExec("activate scope", `UPDATE ingestion_scopes SET active_generation_id = 'g2' WHERE scope_id = $1`, captureScope)
	for _, fact := range captureFixture() {
		mustExec("insert "+fact.id, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, $1, '1.0.0', 'aws-ssm', $1, now(), now(), $5, $6::jsonb)`,
			fact.id, fact.scope, fact.generation, fact.kind, fact.tombstone, fact.payload(t))
	}
}

func sortedFactIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	slices.Sort(ids)
	return ids
}

// TestSSMHostReadersServeLastCompleteCaptureLive proves every SSM host fact
// reader serves each host's last complete capture, and that the SBOM host
// attachment and host application evidence survive a silent generation
// (eshu-hq/eshu#12589).
func TestSSMHostReadersServeLastCompleteCaptureLive(t *testing.T) {
	ctx, database := openSSMHostProofDB(t)
	seedCaptureFixture(ctx, t, database)
	store := postgres.NewFactStore(postgres.SQLDB{DB: database})
	loader, err := ssmhost.NewLoader(sqlQueryer{DB: database})
	if err != nil {
		t.Fatalf("ssmhost.NewLoader: %v", err)
	}

	instances := []string{
		"i-silent", "i-deep", "i-newer", "i-partial", "i-only-partial",
		"i-tombstoned", "i-never", "i-suppressed", "i-retired",
	}
	wantHostRows := []string{
		"deep-g0", "newer-g2-openssl", "partial-g1", "silent-g1", "silent-plat-g1",
		"suppressed-g1", "suppressed-plat-g2",
	}

	fromStore, skipped, truncated, err := store.ListSSMHostFactEnvelopes(ctx, instances, 100)
	if err != nil || skipped != 0 || truncated {
		t.Fatalf("store.ListSSMHostFactEnvelopes = (skipped=%d, truncated=%v, err=%v)", skipped, truncated, err)
	}
	if got := sortedFactIDs(fromStore); !slices.Equal(got, wantHostRows) {
		t.Errorf("store host rows = %v, want %v", got, wantHostRows)
	}

	fromLoader, truncated, err := loader.ListSSMHostFactEnvelopes(ctx, instances, 100)
	if err != nil || truncated {
		t.Fatalf("loader.ListSSMHostFactEnvelopes = (truncated=%v, err=%v)", truncated, err)
	}
	if got := sortedFactIDs(fromLoader); !slices.Equal(got, wantHostRows) {
		t.Errorf("loader host rows = %v, want %v", got, wantHostRows)
	}

	apps, _, err := store.ListActiveSSMHostApplicationFacts(ctx, ssmhost.PackageFilter{Names: []string{"openssl"}, Limit: 100})
	if err != nil {
		t.Fatalf("ListActiveSSMHostApplicationFacts(openssl): %v", err)
	}
	wantApps := []string{"deep-g0", "newer-g2-openssl", "partial-g1", "silent-g1", "suppressed-g1"}
	if got := sortedFactIDs(apps); !slices.Equal(got, wantApps) {
		t.Errorf("openssl application rows = %v, want %v", got, wantApps)
	}

	removed, _, err := store.ListActiveSSMHostApplicationFacts(ctx, ssmhost.PackageFilter{Names: []string{"log4j"}, Limit: 100})
	if err != nil {
		t.Fatalf("ListActiveSSMHostApplicationFacts(log4j): %v", err)
	}
	if got := sortedFactIDs(removed); len(got) != 0 {
		t.Errorf("uninstalled application resurrected from an older capture: %v", got)
	}

	assertSilentHostEvidenceSurvives(t, fromStore)
}

// assertSilentHostEvidenceSurvives measures the two consumer outputs for the
// host that emitted nothing in the active generation.
func assertSilentHostEvidenceSurvives(t *testing.T, hostFacts []facts.Envelope) {
	t.Helper()
	document := facts.Envelope{
		FactID:   "doc-silent",
		FactKind: "sbom.document",
		Payload: map[string]any{
			"document_id":         "doc-silent",
			"document_digest":     "sha256:2222222222222222222222222222222222222222222222222222222222222222",
			"subject_kind":        "host",
			"subject_digest":      "i-silent",
			"parse_status":        "parsed",
			"verification_status": "verified",
			"format":              "cyclonedx",
			"spec_version":        "1.6",
		},
	}
	decisions := sbomattest.BuildSBOMAttestationAttachmentDecisions(append([]facts.Envelope{document}, hostFacts...))
	if len(decisions) != 1 {
		t.Fatalf("SBOM decisions = %d, want 1", len(decisions))
	}
	if decisions[0].AttachmentStatus != sbomattest.SBOMAttachmentAttachedVerified {
		t.Errorf("SBOM host attachment status = %q, want %q",
			decisions[0].AttachmentStatus, sbomattest.SBOMAttachmentAttachedVerified)
	}

	index, err := ssm.BuildIndex(hostFacts, ssm.DefaultBounds(), time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ssm.BuildIndex: %v", err)
	}
	found := false
	for _, record := range ssm.FreshApplications(index) {
		if record.HostInstanceID == "i-silent" && record.PackageName == "openssl" {
			found = true
		}
	}
	if !found {
		t.Error("supply-chain host application evidence for i-silent is missing")
	}
}
