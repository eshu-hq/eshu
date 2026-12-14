// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

const (
	gcpPlaintextScope = "gcp:demo-proj:global:dns"
	gcpPlaintextGen   = "gen-1"
	gcpPlaintextZone  = "//dns.googleapis.com/projects/demo-proj/managedZones/demo-zone"
)

// materializeGCPRecord runs the production handler over one GCP managed zone
// and one gcp_dns_record payload and returns the single stored record.
func materializeGCPRecord(t *testing.T, recordPayload map[string]any) clouddns.Record {
	t.Helper()
	payload := map[string]any{
		"managed_zone_full_resource_name": gcpPlaintextZone,
		"managed_zone_project_id":         "demo-proj",
	}
	for k, v := range recordPayload {
		payload[k] = v
	}
	envelopes := []facts.Envelope{
		{
			FactID: "f-gcp-zone", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
			FactKind: cloud.GCPCloudResourceFactKind, SchemaVersion: cloud.GCPCloudResourceSchemaVersion,
			Payload: map[string]any{
				"full_resource_name": gcpPlaintextZone,
				"asset_type":         "dns.googleapis.com/ManagedZone",
				"project_id":         "demo-proj",
				"location":           "global",
				"display_name":       "example.com.",
			},
		},
		{
			FactID: "f-gcp-rec", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
			FactKind: cloud.GCPDNSRecordFactKind, SchemaVersion: cloud.GCPDNSRecordSchemaVersion,
			Payload: payload,
		},
	}
	store := &stubDNSStore{}
	handler := Handler{
		FactLoader:      stubFactLoader{envelopes: envelopes},
		Store:           store,
		GraphWriter:     &stubGraphWriter{},
		ReadinessLookup: readyAllCloudResources(gcpPlaintextScope, gcpPlaintextGen),
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-gcp-plaintext",
		Domain:       reducercontract.DomainDNSRecordMaterialization,
		ScopeID:      gcpPlaintextScope,
		GenerationID: gcpPlaintextGen,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.replacedRecords) != 1 {
		t.Fatalf("records = %d, want 1", len(store.replacedRecords))
	}
	return store.replacedRecords[0]
}

// TestGCPDNSPlaintextPayloadPopulatesNameAndTargets proves an rc.25 producer
// that emits plaintext record_name and targets lands searchable plaintext in
// dns_records_current with IsFingerprinted=false.
func TestGCPDNSPlaintextPayloadPopulatesNameAndTargets(t *testing.T) {
	t.Parallel()

	got := materializeGCPRecord(t, map[string]any{
		"record_type":             "CNAME",
		"record_name_fingerprint": "fp:rec:1",
		"record_name":             " API.Example.com. ",
		"target_fingerprints":     []string{"fp:tgt:1"},
		"targets":                 []string{"LB.Example.com.", "lb.example.com"},
	})
	if got.IsFingerprinted {
		t.Fatalf("IsFingerprinted = true, want false for a plaintext payload")
	}
	if got.RecordName != "API.Example.com." {
		t.Fatalf("RecordName = %q, want %q", got.RecordName, "API.Example.com.")
	}
	if got.NormalizedRecordName != clouddns.NormalizeDNSName("API.Example.com.") {
		t.Fatalf("NormalizedRecordName = %q, want %q", got.NormalizedRecordName, clouddns.NormalizeDNSName("API.Example.com."))
	}
	want := clouddns.NormalizeUnfingerprintedTargets("CNAME", []string{"LB.Example.com.", "lb.example.com"})
	if !reflect.DeepEqual(got.Targets, want) {
		t.Fatalf("Targets = %#v, want %#v", got.Targets, want)
	}
}

// TestGCPDNSLegacyPayloadFallsBackToFingerprints proves a pre-rc.25 payload
// with only fingerprints keeps its fingerprinted name and targets.
func TestGCPDNSLegacyPayloadFallsBackToFingerprints(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]map[string]any{
		"absent plaintext": {
			"record_type":             "A",
			"record_name_fingerprint": "fp:rec:1",
			"target_fingerprints":     []string{"fp:tgt:1"},
		},
		"blank plaintext": {
			"record_type":             "A",
			"record_name_fingerprint": "fp:rec:1",
			"record_name":             "   ",
			"target_fingerprints":     []string{"fp:tgt:1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := materializeGCPRecord(t, payload)
			if !got.IsFingerprinted {
				t.Fatalf("IsFingerprinted = false, want true for a fingerprint-only payload")
			}
			if got.RecordName != "fp:rec:1" {
				t.Fatalf("RecordName = %q, want fingerprint fp:rec:1", got.RecordName)
			}
			if !reflect.DeepEqual(got.Targets, []string{"fp:tgt:1"}) {
				t.Fatalf("Targets = %#v, want fingerprint targets", got.Targets)
			}
		})
	}
}

// TestGCPDNSPlaintextNameWithFingerprintOnlyTargets covers a record whose
// producer kept the targets fingerprint-only (TXT-style free text) while
// emitting a plaintext name. The name is plaintext; the targets stay
// fingerprints, so the record stays IsFingerprinted, matching the redacted
// Cloudflare contract.
func TestGCPDNSPlaintextNameWithFingerprintOnlyTargets(t *testing.T) {
	t.Parallel()

	got := materializeGCPRecord(t, map[string]any{
		"record_type":             "TXT",
		"record_name_fingerprint": "fp:rec:txt",
		"record_name":             "_verify.example.com.",
		"target_fingerprints":     []string{"fp:txt:1"},
	})
	if !got.IsFingerprinted {
		t.Fatalf("IsFingerprinted = false, want true while targets are fingerprints")
	}
	if got.RecordName != "_verify.example.com." {
		t.Fatalf("RecordName = %q, want plaintext name", got.RecordName)
	}
	if got.NormalizedRecordName != clouddns.NormalizeDNSName("_verify.example.com.") {
		t.Fatalf("NormalizedRecordName = %q, want normalized plaintext", got.NormalizedRecordName)
	}
	if !reflect.DeepEqual(got.Targets, []string{"fp:txt:1"}) {
		t.Fatalf("Targets = %#v, want fingerprint targets", got.Targets)
	}
}

// TestGCPDNSRecordUIDStableAcrossPlaintextUpgrade proves the record identity
// stays anchored on the required record_name_fingerprint, so a producer that
// upgrades to plaintext replaces its legacy row instead of adding a duplicate.
func TestGCPDNSRecordUIDStableAcrossPlaintextUpgrade(t *testing.T) {
	t.Parallel()

	legacy := materializeGCPRecord(t, map[string]any{
		"record_type":             "A",
		"record_name_fingerprint": "fp:rec:1",
		"target_fingerprints":     []string{"fp:tgt:1"},
	})
	plaintext := materializeGCPRecord(t, map[string]any{
		"record_type":             "A",
		"record_name_fingerprint": "fp:rec:1",
		"record_name":             "api.example.com.",
		"target_fingerprints":     []string{"fp:tgt:1"},
		"targets":                 []string{"10.0.0.1"},
	})
	if legacy.RecordUID == "" || legacy.RecordUID != plaintext.RecordUID {
		t.Fatalf("RecordUID legacy=%q plaintext=%q, want equal and non-empty", legacy.RecordUID, plaintext.RecordUID)
	}
}

// TestGCPDNSPlaintextTargetsWithoutPlaintextNameStayFingerprinted proves an
// asymmetric payload (plaintext targets, blank record_name) keeps the
// fingerprint-named row fingerprinted, with fingerprint targets, instead of
// marking a fingerprint-named row unfingerprinted.
func TestGCPDNSPlaintextTargetsWithoutPlaintextNameStayFingerprinted(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]map[string]any{
		"absent record_name": {
			"record_type":             "CNAME",
			"record_name_fingerprint": "fp:rec:1",
			"target_fingerprints":     []string{"fp:tgt:1"},
			"targets":                 []string{"lb.example.com."},
		},
		"blank record_name": {
			"record_type":             "CNAME",
			"record_name_fingerprint": "fp:rec:1",
			"record_name":             "  ",
			"target_fingerprints":     []string{"fp:tgt:1"},
			"targets":                 []string{"lb.example.com."},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := materializeGCPRecord(t, payload)
			if !got.IsFingerprinted {
				t.Fatalf("IsFingerprinted = false, want true for a fingerprint-named row")
			}
			if got.RecordName != "fp:rec:1" {
				t.Fatalf("RecordName = %q, want the fingerprint", got.RecordName)
			}
			if !reflect.DeepEqual(got.Targets, []string{"fp:tgt:1"}) {
				t.Fatalf("Targets = %#v, want fingerprint targets", got.Targets)
			}
		})
	}
}
