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
	sbomattest "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/sbom"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
)

const (
	captureScope        = "aws-ssm://222222222222/us-east-1"
	captureRetiredScope = "aws-ssm://333333333333/us-east-1"
	captureOne          = "2026-12-07T00:00:00Z"
	captureTwo          = "2026-12-07T01:00:00Z"
)

type captureFact struct {
	id, scope, generation, instance, kind, capture, name string
	// inventory marks ssm_inventory platform evidence, governed by
	// capture_time; other platform rows are DescribeInstanceInformation
	// evidence, governed by observation_time.
	inventory, tombstone bool
}

func (f captureFact) payload(t *testing.T) string {
	t.Helper()
	payload := map[string]any{
		"partition": "aws", "account_id": "222222222222", "region": "us-east-1",
		"resource_type": "AWS::EC2::Instance", "schema_version": "1.0.0",
	}
	// An empty instance leaves the key out: a row that names no host.
	if f.instance != "" {
		payload["instance_id"] = f.instance
	}
	if f.kind == cloud.SSMHostApplicationFactKind {
		payload["source_type"] = "AWS:Application"
		payload["capture_time"] = f.capture
		payload["name"] = f.name
		payload["version"] = "1.0.0"
	} else {
		payload["platform_name"] = "Amazon Linux"
		if f.inventory {
			payload["source_type"] = "ssm_inventory"
			payload["capture_time"] = f.capture
			payload["observation_time"] = captureOne
		} else {
			payload["source_type"] = "describe_instance_information"
			payload["observation_time"] = f.capture
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", f.id, err)
	}
	return string(raw)
}

// captureFixture is one scope history: g0 < g1 < never-activated and failed
// attempts < g2 (active), plus g-replay (ingested before g1, activated after
// it) and a retired scope with no active generation.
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
	inventory := func(id, generation, instance, capture string) captureFact {
		row := platform(id, generation, instance, capture)
		row.inventory = true
		return row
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
		// A newer capture_time the consumer cannot parse does not replace a
		// complete capture.
		app("garbage-g1", "g1", "i-garbage", captureOne, "openssl"),
		app("garbage-g2", "g2", "i-garbage", "not-a-time", "openssl"),
		app("badday-g1", "g1", "i-badday", captureOne, "openssl"),
		app("badday-g2", "g2", "i-badday", "2026-02-30T00:00:00Z", "openssl"),
		// Malformed or mixed platform times, both provenances.
		platform("badobs-g1", "g1", "i-badobs", captureOne),
		platform("badobs-g2", "g2", "i-badobs", "not-a-time"),
		platform("mixedobs-g1", "g1", "i-mixedobs", captureOne),
		platform("mixedobs-g2-a", "g2", "i-mixedobs", captureTwo),
		platform("mixedobs-g2-b", "g2", "i-mixedobs", ""),
		inventory("mixedinv-g1", "g1", "i-mixedinv", captureOne),
		inventory("mixedinv-g2-a", "g2", "i-mixedinv", captureOne),
		inventory("mixedinv-g2-b", "g2", "i-mixedinv", captureTwo),
		inventory("badinv-g1", "g1", "i-badinv", captureOne),
		inventory("badinv-g2", "g2", "i-badinv", ""),
		// The generation activated last wins over the one ingested last.
		app("replay-g1", "g1", "i-replay", captureOne, "openssl"),
		app("replay-replayed", "g-replay", "i-replay", captureTwo, "openssl"),
		// No instance_id: served from the active generation only, so the
		// consumer still quarantines it.
		app("noid-g1", "g1", "", captureOne, "openssl"),
		app("noid-g2", "g2", "", captureTwo, "openssl"),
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
	// ingested and activated are minute offsets; a negative activated means
	// the generation was never activated.
	for _, generation := range []struct {
		scope, id, status   string
		ingested, activated int
	}{
		{captureScope, "g0", "superseded", 0, 0},
		{captureScope, "g-replay", "superseded", 5, 15},
		{captureScope, "g1", "superseded", 10, 10},
		{captureScope, "g-pending", "superseded", 20, -1},
		{captureScope, "g-failed", "failed", 30, -1},
		{captureScope, "g2", "active", 40, 40},
		{captureRetiredScope, "r1", "superseded", 50, 50},
	} {
		var activatedAt any
		if generation.activated >= 0 {
			activatedAt = base.Add(time.Duration(generation.activated) * time.Minute)
		}
		mustExec("insert generation "+generation.id, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, $4, $5, '{}'::jsonb)`,
			generation.id, generation.scope, base.Add(time.Duration(generation.ingested)*time.Minute),
			generation.status, activatedAt)
	}
	mustExec("activate scope", `UPDATE ingestion_scopes SET active_generation_id = 'g2' WHERE scope_id = $1`, captureScope)
	for _, fact := range captureFixture() {
		mustExec("insert "+fact.id, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', 'aws-ssm', $1, now(), now(), $5, $6::jsonb)`,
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
	store := factstore.NewFactStore(postgres.SQLDB{DB: database})
	loader, err := ssmhost.NewLoader(sqlQueryer{DB: database})
	if err != nil {
		t.Fatalf("ssmhost.NewLoader: %v", err)
	}

	instances := []string{
		"i-silent", "i-deep", "i-newer", "i-partial", "i-only-partial",
		"i-tombstoned", "i-never", "i-suppressed", "i-retired", "i-garbage", "i-badday",
		"i-badobs", "i-mixedobs", "i-mixedinv", "i-badinv", "i-replay",
	}
	wantHostRows := []string{
		"badday-g1", "badinv-g1", "badobs-g1", "deep-g0", "garbage-g1", "mixedinv-g1",
		"mixedobs-g1", "newer-g2-openssl", "partial-g1", "replay-replayed", "silent-g1",
		"silent-plat-g1", "suppressed-g1", "suppressed-plat-g2",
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
	wantApps := []string{
		"badday-g1", "deep-g0", "garbage-g1", "newer-g2-openssl", "noid-g2", "partial-g1",
		"replay-replayed", "silent-g1", "suppressed-g1",
	}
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

	// A scope-only read keeps the row with no instance_id for quarantine.
	scoped, _, err := loader.ListActiveHostFactEnvelopes(ctx, ssmhost.Filter{ScopeIDs: []string{captureScope}, Limit: 100})
	if err != nil {
		t.Fatalf("ListActiveHostFactEnvelopes(scope): %v", err)
	}
	wantScoped := append(slices.Clone(wantHostRows), "noid-g2")
	slices.Sort(wantScoped)
	if got := sortedFactIDs(scoped); !slices.Equal(got, wantScoped) {
		t.Errorf("scope rows = %v, want %v", got, wantScoped)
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
