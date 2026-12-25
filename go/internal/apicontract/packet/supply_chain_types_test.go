// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packet

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestFindingResultSubjectAndEOLRiskJSONRoundTrip pins the wire keys and
// round-trip fidelity for FindingResult's host/AMI subject fields and EOLRisk
// metadata (#12310), including omitempty behavior when absent.
func TestFindingResultSubjectAndEOLRiskJSONRoundTrip(t *testing.T) {
	t.Parallel()

	populated := FindingResult{
		FindingID:      "finding-host-1",
		AdvisoryID:     "CVE-2026-12310",
		PackageID:      "pkg:maven/org.apache.tomcat/tomcat-catalina@8.5.90",
		PackageName:    "tomcat-catalina",
		Status:         "affected_exact",
		SubjectKind:    "ami",
		SubjectID:      "ami-0123456789abcdef0",
		HostInstanceID: "i-0abc123def4567890",
		EOLRisk: &EOLRisk{
			Status:            "eol",
			Cycle:             "8.5",
			EOLDate:           "2024-03-31",
			SupportDate:       "2024-03-31",
			MaintenanceStatus: "eol",
			Product:           "tomcat",
			Vendor:            "apache",
			Reason:            "Apache Tomcat 8.5 reached end-of-life on 2024-03-31",
			SnapshotDate:      "2026-06-01",
			SnapshotAgeDays:   14,
			Stale:             true,
		},
	}

	raw, err := json.Marshal(populated)
	if err != nil {
		t.Fatalf("json.Marshal(populated) error = %v", err)
	}

	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json.Unmarshal(wire) error = %v", err)
	}
	if wire["subject_kind"] != "ami" {
		t.Fatalf("wire.subject_kind = %#v, want ami", wire["subject_kind"])
	}
	if wire["subject_id"] != "ami-0123456789abcdef0" {
		t.Fatalf("wire.subject_id = %#v, want ami-0123456789abcdef0", wire["subject_id"])
	}
	if wire["host_instance_id"] != "i-0abc123def4567890" {
		t.Fatalf("wire.host_instance_id = %#v, want i-0abc123def4567890", wire["host_instance_id"])
	}

	eolWire, ok := wire["eol_risk"].(map[string]any)
	if !ok {
		t.Fatalf("wire.eol_risk = %#v, want object", wire["eol_risk"])
	}
	wantEOLKeys := []string{
		"status", "cycle", "eol_date", "support_date", "maintenance_status",
		"product", "vendor", "reason", "snapshot_date", "snapshot_age_days", "stale",
	}
	for _, key := range wantEOLKeys {
		if _, exists := eolWire[key]; !exists {
			t.Errorf("wire.eol_risk missing key %q", key)
		}
	}

	var roundTrip FindingResult
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal(roundTrip) error = %v", err)
	}
	if !reflect.DeepEqual(roundTrip, populated) {
		t.Fatalf("roundTrip = %+v, want %+v", roundTrip, populated)
	}

	minimal := FindingResult{FindingID: "finding-container-1"}
	minRaw, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("json.Marshal(minimal) error = %v", err)
	}
	var minWire map[string]any
	if err := json.Unmarshal(minRaw, &minWire); err != nil {
		t.Fatalf("json.Unmarshal(minWire) error = %v", err)
	}
	for _, omitted := range []string{"subject_kind", "subject_id", "host_instance_id", "eol_risk"} {
		if _, exists := minWire[omitted]; exists {
			t.Errorf("minimal FindingResult unexpectedly serialized %q: %#v", omitted, minWire[omitted])
		}
	}

	sparseEOLRaw, err := json.Marshal(EOLRisk{Status: "unknown"})
	if err != nil {
		t.Fatalf("json.Marshal(sparse EOLRisk) error = %v", err)
	}
	var sparseEOL map[string]any
	if err := json.Unmarshal(sparseEOLRaw, &sparseEOL); err != nil {
		t.Fatalf("json.Unmarshal(sparse EOLRisk) error = %v", err)
	}
	if len(sparseEOL) != 1 || sparseEOL["status"] != "unknown" {
		t.Fatalf("sparse EOLRisk serialized %#v, want only status=unknown", sparseEOL)
	}
}

func TestFindingResultRepositoryNameJSONRoundTrip(t *testing.T) {
	t.Parallel()

	populated := FindingResult{
		FindingID:      "finding-repo-name-1",
		RepositoryID:   "repo-1",
		RepositoryName: "acme/payments-api",
	}
	raw, err := json.Marshal(populated)
	if err != nil {
		t.Fatalf("json.Marshal(populated) error = %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json.Unmarshal(wire) error = %v", err)
	}
	if wire["repository_name"] != "acme/payments-api" {
		t.Fatalf("wire.repository_name = %#v, want acme/payments-api", wire["repository_name"])
	}
	var roundTrip FindingResult
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal(roundTrip) error = %v", err)
	}
	if roundTrip.RepositoryName != populated.RepositoryName {
		t.Fatalf("roundTrip.RepositoryName = %q, want %q", roundTrip.RepositoryName, populated.RepositoryName)
	}

	withoutName := FindingResult{FindingID: "finding-repo-name-2", RepositoryID: "repo-2"}
	minRaw, err := json.Marshal(withoutName)
	if err != nil {
		t.Fatalf("json.Marshal(withoutName) error = %v", err)
	}
	var minWire map[string]any
	if err := json.Unmarshal(minRaw, &minWire); err != nil {
		t.Fatalf("json.Unmarshal(minWire) error = %v", err)
	}
	if _, exists := minWire["repository_name"]; exists {
		t.Fatalf("withoutName unexpectedly serialized repository_name: %#v", minWire["repository_name"])
	}
}
