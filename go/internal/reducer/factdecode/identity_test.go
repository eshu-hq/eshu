// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factdecode

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestBlankIdentityErrorQuarantinesAsInputInvalid(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{FactID: "fact-1", FactKind: "incident.record"}
	err := BlankIdentityError(env.FactKind, "provider_incident_id")
	if !errors.Is(err, ErrBlankIdentity) {
		t.Fatalf("BlankIdentityError() = %v, want errors.Is ErrBlankIdentity", err)
	}
	q, quarantined, fatal := PartitionDecodeFailures(env, err)
	if fatal != nil || !quarantined {
		t.Fatalf("PartitionDecodeFailures() = (%+v, %t, %v), want quarantined", q, quarantined, fatal)
	}
	if q.FactID != "fact-1" || q.Field != "provider_incident_id" || q.Classification != factschema.ClassificationInputInvalid {
		t.Fatalf("quarantined fact = %+v", q)
	}
}

func TestDedupeQuarantinedKeepsFirstPerFactID(t *testing.T) {
	t.Parallel()

	handler := []QuarantinedFact{
		{FactID: "a", FactKind: "incident.record", Field: "provider_incident_id"},
		{FactID: "b", FactKind: "incident.alert", Field: "alert_id"},
	}
	readModel := []QuarantinedFact{
		{FactID: "a", FactKind: "incident.record", Field: "provider_incident_id"},
		{FactID: "c", FactKind: "incident_routing.observed_pagerduty_service", Field: "service_id"},
		{FactID: "", FactKind: "incident.alert", Field: "alert_id"},
		{FactID: "", FactKind: "incident.alert", Field: "incident_id"},
	}
	got := DedupeQuarantined(handler, readModel)
	wantIDs := []string{"a", "b", "c", "", ""}
	if len(got) != len(wantIDs) {
		t.Fatalf("DedupeQuarantined() len = %d (%+v), want %d", len(got), got, len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].FactID != id {
			t.Fatalf("DedupeQuarantined()[%d].FactID = %q, want %q (%+v)", i, got[i].FactID, id, got)
		}
	}
	if DedupeQuarantined(nil, nil) != nil {
		t.Fatal("DedupeQuarantined(nil, nil) != nil")
	}
}
