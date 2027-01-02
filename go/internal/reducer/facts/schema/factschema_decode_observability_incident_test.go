// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

import (
	"maps"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/incident"
	factdecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
)

type obsIncidentDecodeCase struct {
	kind   string
	valid  map[string]any
	wantID string
	decode func(facts.Envelope) (string, error)
}

func obsIncidentDecodeCases() []obsIncidentDecodeCase {
	return []obsIncidentDecodeCase{
		{
			kind:   facts.ObservabilitySourceInstanceFactKind,
			valid:  map[string]any{"source_instance_id": "graf-1"},
			wantID: "graf-1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeObservabilitySourceInstance(e)
				return v.SourceInstanceID, err
			},
		},
		{
			kind:   facts.ObservabilityContactPointFactKind,
			valid:  map[string]any{"source_instance_id": "graf-1", "contact_point_uid": "cp-1"},
			wantID: "cp-1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeObservabilityContactPoint(e)
				return v.ContactPointUID, err
			},
		},
		{
			kind:   facts.ObservabilityActiveAlertFactKind,
			valid:  map[string]any{"source_instance_id": "graf-1", "alert_uid": "al-1"},
			wantID: "al-1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeObservabilityActiveAlert(e)
				return v.AlertUID, err
			},
		},
		{
			kind:   facts.ObservabilityServiceGraphEdgeFactKind,
			valid:  map[string]any{"source_instance_id": "tempo-1", "client_service": "api", "server_service": "db"},
			wantID: "api->db",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeObservabilityServiceGraphEdge(e)
				return v.ClientService + "->" + v.ServerService, err
			},
		},
		{
			kind: incident.IncidentRoutingObservedPagerDutyIntegrationFactKind,
			valid: map[string]any{
				"provider":             "pagerduty",
				"source_class":         "observed",
				"source_kind":          "pagerduty_api",
				"outcome":              "observed",
				"resource_class":       "integration",
				"provider_object_id":   "PINT1",
				"scope_id":             "pd:acme",
				"declared_match_state": "matched",
				"redaction_state":      "none",
				"integration_id":       "PINT1",
			},
			wantID: "PINT1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedPagerDutyIntegration(e)
				return v.IntegrationID, err
			},
		},
		{
			kind:   incident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
			valid:  map[string]any{"provider": "pagerduty", "policy_id": "PEP1"},
			wantID: "PEP1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(e)
				return v.PolicyID, err
			},
		},
		{
			kind:   incident.IncidentRoutingObservedPagerDutyScheduleFactKind,
			valid:  map[string]any{"provider": "pagerduty", "schedule_id": "PSCH1"},
			wantID: "PSCH1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedPagerDutySchedule(e)
				return v.ScheduleID, err
			},
		},
		{
			kind:   incident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
			valid:  map[string]any{"provider": "pagerduty", "dependency_id": "PDEP1", "supporting_service_id": "PSVC1", "dependent_service_id": "PBIZ1"},
			wantID: "PDEP1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedPagerDutyServiceDependency(e)
				return v.DependencyID, err
			},
		},
		{
			kind:   incident.IncidentAlertFactKind,
			valid:  map[string]any{"provider": "pagerduty", "incident_id": "PINC1", "alert_id": "PAL1"},
			wantID: "PAL1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentAlert(e)
				return v.AlertID, err
			},
		},
	}
}

func TestDecodeObservabilityAndIncidentReadModelSeams(t *testing.T) {
	t.Parallel()
	cases := obsIncidentDecodeCases()
	if got, want := len(cases), 9; got != want {
		t.Fatalf("decoder cases = %d, want %d", got, want)
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			env := facts.Envelope{
				FactID:        "fact-" + tc.kind,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       tc.valid,
			}
			got, err := tc.decode(env)
			if err != nil {
				t.Fatalf("decode valid %s: %v", tc.kind, err)
			}
			if got != tc.wantID {
				t.Fatalf("decode %s id = %q, want %q", tc.kind, got, tc.wantID)
			}

			badEnv := facts.Envelope{
				FactID:        "fact-bad-" + tc.kind,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       map[string]any{},
			}
			_, invalidErr := tc.decode(badEnv)
			if invalidErr == nil {
				t.Fatalf("decode empty payload %s succeeded, want input_invalid error", tc.kind)
			}
			if _, quarantined, fatal := factdecode.PartitionDecodeFailures(badEnv, invalidErr); fatal != nil || !quarantined {
				t.Fatalf("PartitionDecodeFailures(%s) = (quarantined=%v, fatal=%v), want (true, nil)", tc.kind, quarantined, fatal)
			}
		})
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestDecodeVendorNeutralIncidentRoutingObservedSeams(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind        string
		valid       map[string]any
		requiredKey string
		wantSummary string
		decode      func(facts.Envelope) (string, error)
	}{
		{
			kind: incident.IncidentRoutingObservedServiceFactKind,
			valid: map[string]any{
				"provider":             "opsgenie",
				"source_class":         "observed",
				"source_kind":          "opsgenie_api",
				"outcome":              "observed",
				"resource_class":       "service",
				"provider_object_id":   "OSVC1",
				"scope_id":             "incident_routing:opsgenie:prod",
				"declared_match_state": "matched",
				"redaction_state":      "redacted",
				"service_id":           "OSVC1",
				"name":                 "Checkout API",
			},
			requiredKey: "service_id",
			wantSummary: "opsgenie:OSVC1:Checkout API",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedService(e)
				return v.Provider + ":" + v.ServiceID + ":" + derefString(v.Name), err
			},
		},
		{
			kind: incident.IncidentRoutingObservedIntegrationFactKind,
			valid: map[string]any{
				"provider":             "opsgenie",
				"source_class":         "observed",
				"source_kind":          "opsgenie_api",
				"outcome":              "observed",
				"resource_class":       "service_integration",
				"provider_object_id":   "OINT1",
				"scope_id":             "incident_routing:opsgenie:prod",
				"declared_match_state": "matched",
				"redaction_state":      "redacted",
				"integration_id":       "OINT1",
				"name":                 "Datadog",
			},
			requiredKey: "integration_id",
			wantSummary: "opsgenie:OINT1:Datadog",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedIntegration(e)
				return v.Provider + ":" + v.IntegrationID + ":" + derefString(v.Name), err
			},
		},
		{
			kind: incident.IncidentRoutingObservedEscalationPolicyFactKind,
			valid: map[string]any{
				"provider":  "opsgenie",
				"policy_id": "OEP1",
				"name":      "Payments Escalation",
			},
			requiredKey: "policy_id",
			wantSummary: "opsgenie:OEP1:Payments Escalation",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedEscalationPolicy(e)
				return v.Provider + ":" + v.PolicyID + ":" + derefString(v.Name), err
			},
		},
		{
			kind: incident.IncidentRoutingObservedScheduleFactKind,
			valid: map[string]any{
				"provider":    "opsgenie",
				"schedule_id": "OSCH1",
				"name":        "Payments On-Call",
			},
			requiredKey: "schedule_id",
			wantSummary: "opsgenie:OSCH1:Payments On-Call",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedSchedule(e)
				return v.Provider + ":" + v.ScheduleID + ":" + derefString(v.Name), err
			},
		},
		{
			kind: incident.IncidentRoutingObservedServiceDependencyFactKind,
			valid: map[string]any{
				"provider":              "opsgenie",
				"dependency_id":         "ODEP1",
				"dependent_service_id":  "OBIZ1",
				"supporting_service_id": "OSVC1",
			},
			requiredKey: "dependency_id",
			wantSummary: "opsgenie:ODEP1:OBIZ1->OSVC1",
			decode: func(e facts.Envelope) (string, error) {
				v, err := DecodeIncidentRoutingObservedServiceDependency(e)
				return v.Provider + ":" + v.DependencyID + ":" + v.DependentServiceID + "->" + v.SupportingServiceID, err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()

			env := facts.Envelope{
				FactID:        "fact-" + tc.kind,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       tc.valid,
			}
			got, err := tc.decode(env)
			if err != nil {
				t.Fatalf("decode valid %s: %v", tc.kind, err)
			}
			if got != tc.wantSummary {
				t.Fatalf("decode %s = %q, want %q", tc.kind, got, tc.wantSummary)
			}

			missingReq := maps.Clone(tc.valid)
			delete(missingReq, tc.requiredKey)
			badEnv := facts.Envelope{
				FactID:        "fact-missing-" + tc.kind,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       missingReq,
			}
			if _, err := tc.decode(badEnv); err == nil {
				t.Fatalf("decode %s missing %q succeeded, want input_invalid error", tc.kind, tc.requiredKey)
			} else if _, quarantined, fatal := factdecode.PartitionDecodeFailures(badEnv, err); fatal != nil || !quarantined {
				t.Fatalf("PartitionDecodeFailures(%s missing %q) = (quarantined=%v, fatal=%v), want (true, nil)", tc.kind, tc.requiredKey, quarantined, fatal)
			}
		})
	}
}
