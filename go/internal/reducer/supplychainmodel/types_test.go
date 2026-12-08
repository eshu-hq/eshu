// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychainmodel

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestAttachmentSubjectIdentityAndEOLRiskJSON pins the additive host/AMI
// subject identity fields on Attachment and the JSON wire contract for EOLRisk
// emitted by the supply-chain reducer (#12310).
func TestAttachmentSubjectIdentityAndEOLRiskJSON(t *testing.T) {
	t.Parallel()

	att := Attachment{
		FactID:        "fact-att-1",
		DocumentID:    "doc-ami-1",
		SubjectDigest: "",
		SubjectKind:   "ami",
		SubjectID:     "ami-0123456789abcdef0",
		Status:        "verified",
	}
	if att.SubjectKind != "ami" || att.SubjectID != "ami-0123456789abcdef0" {
		t.Fatalf("Attachment subject identity = (%q, %q), want (ami, ami-0123456789abcdef0)", att.SubjectKind, att.SubjectID)
	}

	full := EOLRisk{
		Status:            "eol",
		Cycle:             "8",
		EOLDate:           "2026-03-31",
		SupportDate:       "2022-03-31",
		MaintenanceStatus: "eol",
		Product:           "temurin",
		Vendor:            "eclipse-adoptium",
		Reason:            "Eclipse Temurin 8 reached end-of-life",
		SnapshotDate:      "2026-06-01",
		SnapshotAgeDays:   7,
		Stale:             true,
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("json.Marshal(EOLRisk) error = %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json.Unmarshal(wire) error = %v", err)
	}
	wantKeys := map[string]any{
		"status":             "eol",
		"cycle":              "8",
		"eol_date":           "2026-03-31",
		"support_date":       "2022-03-31",
		"maintenance_status": "eol",
		"product":            "temurin",
		"vendor":             "eclipse-adoptium",
		"reason":             "Eclipse Temurin 8 reached end-of-life",
		"snapshot_date":      "2026-06-01",
		"snapshot_age_days":  float64(7),
		"stale":              true,
	}
	if !reflect.DeepEqual(wire, wantKeys) {
		t.Fatalf("EOLRisk wire JSON = %#v, want %#v", wire, wantKeys)
	}

	var roundTrip EOLRisk
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("json.Unmarshal(EOLRisk) error = %v", err)
	}
	if !reflect.DeepEqual(roundTrip, full) {
		t.Fatalf("roundTrip = %+v, want %+v", roundTrip, full)
	}

	minimalRaw, err := json.Marshal(EOLRisk{Status: "supported"})
	if err != nil {
		t.Fatalf("json.Marshal(minimal EOLRisk) error = %v", err)
	}
	var minimalWire map[string]any
	if err := json.Unmarshal(minimalRaw, &minimalWire); err != nil {
		t.Fatalf("json.Unmarshal(minimalWire) error = %v", err)
	}
	if len(minimalWire) != 1 || minimalWire["status"] != "supported" {
		t.Fatalf("minimal EOLRisk wire JSON = %#v, want only status=supported", minimalWire)
	}
}
