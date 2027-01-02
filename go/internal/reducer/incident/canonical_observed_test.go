// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
)

func TestExtractPagerDutyTopologyRowsAcceptsCanonicalObservedKinds(t *testing.T) {
	t.Parallel()

	svc := pdServiceEnvelope()
	svc.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
	svc.FactID = "f-canon-svc"

	pol := pdPolicyEnvelope()
	pol.FactKind = factsincident.IncidentRoutingObservedEscalationPolicyFactKind
	pol.FactID = "f-canon-pol"

	sched := pdScheduleEnvelope()
	sched.FactKind = factsincident.IncidentRoutingObservedScheduleFactKind
	sched.FactID = "f-canon-sched"

	dep := pdEnvelope("f-canon-dep", factsincident.IncidentRoutingObservedServiceDependencyFactKind, map[string]any{
		"provider":              "pagerduty",
		"dependency_id":         "DEP1",
		"dependent_service_id":  "P123",
		"supporting_service_id": "P123",
	})

	nodes, edges, _, quarantined, err := ExtractPagerDutyTopologyRows(
		nil,
		[]facts.Envelope{svc, pol, sched, dep, pdIncidentEnvelope()},
	)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0", len(quarantined))
	}
	if got := len(pdFindNodes(nodes, topologyLabelPagerDutyService)); got != 1 {
		t.Fatalf("service nodes = %d, want 1", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelEscalationPolicy)); got != 1 {
		t.Fatalf("escalation policy nodes = %d, want 1", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelOnCallSchedule)); got != 1 {
		t.Fatalf("schedule nodes = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "ESCALATES_VIA")); got != 1 {
		t.Fatalf("ESCALATES_VIA edges = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "ROUTES_TO_SCHEDULE")); got != 1 {
		t.Fatalf("ROUTES_TO_SCHEDULE edges = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "DEPENDS_ON_SERVICE")); got != 1 {
		t.Fatalf("DEPENDS_ON_SERVICE edges = %d, want 1", got)
	}
}

func TestBuildIncidentRoutingEvidenceInputsDualEmissionConvergesWithoutFalseAmbiguity(t *testing.T) {
	t.Parallel()

	legacy := pdServiceEnvelope()
	canonical := pdServiceEnvelope()
	canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
	canonical.FactID = "f-canon-svc"

	inputsLegacyFirst, quarantinedA, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
		Facts: []facts.Envelope{pdIncidentEnvelope(), legacy, canonical},
	})
	if err != nil {
		t.Fatalf("buildIncidentRoutingEvidenceInputs(legacy-first) error = %v", err)
	}
	inputsCanonicalFirst, quarantinedB, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
		Facts: []facts.Envelope{pdIncidentEnvelope(), canonical, legacy},
	})
	if err != nil {
		t.Fatalf("buildIncidentRoutingEvidenceInputs(canonical-first) error = %v", err)
	}
	if len(quarantinedA) != 0 || len(quarantinedB) != 0 {
		t.Fatalf("quarantined = %d / %d, want 0", len(quarantinedA), len(quarantinedB))
	}
	if !reflect.DeepEqual(inputsLegacyFirst, inputsCanonicalFirst) {
		t.Fatalf("consistent dual-emission must be order-independent:\nlegacy-first:    %#v\ncanonical-first: %#v", inputsLegacyFirst, inputsCanonicalFirst)
	}
	if len(inputsLegacyFirst) != 1 {
		t.Fatalf("len(inputs) = %d, want 1", len(inputsLegacyFirst))
	}
	if got := len(inputsLegacyFirst[0].Observed); got != 1 {
		t.Fatalf("len(inputs[0].Observed) = %d, want 1 (dual-emitted legacy+canonical mirrors must converge)", got)
	}
	rows, _ := ExtractIncidentRoutingEvidenceRows(inputsLegacyFirst[0])
	if len(rows) != 1 {
		t.Fatalf("ExtractIncidentRoutingEvidenceRows() rows = %d, want 1 exact live-only row", len(rows))
	}
	if gotKind := rows[0]["evidence_kind"]; gotKind != factsincident.IncidentRoutingObservedServiceFactKind {
		t.Fatalf("rows[0][evidence_kind] = %v, want %q", gotKind, factsincident.IncidentRoutingObservedServiceFactKind)
	}
}

func TestBuildIncidentRoutingEvidenceInputsDualEmissionOrderIndependentAmbiguity(t *testing.T) {
	t.Parallel()

	t.Run("same_kind_legacy_ambiguity_both_orders", func(t *testing.T) {
		t.Parallel()

		legacy1 := pdServiceEnvelope()
		legacy1.FactID = "f-legacy-1"
		legacy2 := pdServiceEnvelope()
		legacy2.FactID = "f-legacy-2"
		legacy2.Payload = clonePayload(legacy2.Payload)
		legacy2.Payload["status"] = "disabled"

		canonical := pdServiceEnvelope()
		canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canonical.FactID = "f-canon-1"

		gotA, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), canonical, legacy1, legacy2},
		})
		if err != nil {
			t.Fatalf("order A error = %v", err)
		}
		gotB, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), legacy2, legacy1, canonical},
		})
		if err != nil {
			t.Fatalf("order B error = %v", err)
		}
		if !reflect.DeepEqual(gotA, gotB) {
			t.Fatalf("same-kind ambiguity must be order-independent:\norder A: %#v\norder B: %#v", gotA, gotB)
		}
		if len(gotA) != 1 || len(gotA[0].Observed) != 3 {
			t.Fatalf("len(Observed) = %d, want 3 (all legacy + canonical retained)", len(gotA[0].Observed))
		}
		rows, _ := ExtractIncidentRoutingEvidenceRows(gotA[0])
		if len(rows) != 0 {
			t.Fatalf("same-kind ambiguity must not emit an exact live row, got %v", rows)
		}
	})

	t.Run("same_kind_canonical_ambiguity_both_orders", func(t *testing.T) {
		t.Parallel()

		legacy := pdServiceEnvelope()
		legacy.FactID = "f-legacy-1"

		canon1 := pdServiceEnvelope()
		canon1.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canon1.FactID = "f-canon-1"

		canon2 := pdServiceEnvelope()
		canon2.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canon2.FactID = "f-canon-2"
		canon2.Payload = clonePayload(canon2.Payload)
		canon2.Payload["status"] = "disabled"

		gotA, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), legacy, canon2, canon1},
		})
		if err != nil {
			t.Fatalf("order A error = %v", err)
		}
		gotB, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), canon1, canon2, legacy},
		})
		if err != nil {
			t.Fatalf("order B error = %v", err)
		}
		if !reflect.DeepEqual(gotA, gotB) {
			t.Fatalf("canonical same-kind ambiguity must be order-independent:\norder A: %#v\norder B: %#v", gotA, gotB)
		}
		if len(gotA) != 1 || len(gotA[0].Observed) != 3 {
			t.Fatalf("len(Observed) = %d, want 3", len(gotA[0].Observed))
		}
	})

	t.Run("conflicting_single_mirrors_keep_both_deterministically", func(t *testing.T) {
		t.Parallel()

		legacy := pdServiceEnvelope()
		legacy.FactID = "f-legacy-1"

		canonical := pdServiceEnvelope()
		canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canonical.FactID = "f-canon-1"
		canonical.Payload = clonePayload(canonical.Payload)
		canonical.Payload["status"] = "disabled"

		gotA, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), legacy, canonical},
		})
		if err != nil {
			t.Fatalf("order A error = %v", err)
		}
		gotB, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), canonical, legacy},
		})
		if err != nil {
			t.Fatalf("order B error = %v", err)
		}
		if !reflect.DeepEqual(gotA, gotB) {
			t.Fatalf("conflicting mirrors must be order-independent:\norder A: %#v\norder B: %#v", gotA, gotB)
		}
		if len(gotA) != 1 || len(gotA[0].Observed) != 2 {
			t.Fatalf("conflicting mirrors len(Observed) = %d, want 2", len(gotA[0].Observed))
		}
		rows, _ := ExtractIncidentRoutingEvidenceRows(gotA[0])
		if len(rows) != 0 {
			t.Fatalf("conflicting mirrors must surface ambiguity (0 exact rows), got %v", rows)
		}
	})

	t.Run("distinct_providers_and_services_sorted_deterministically", func(t *testing.T) {
		t.Parallel()

		pdB := pdServiceEnvelope()
		pdB.FactID = "f-pd-b"
		pdB.Payload = clonePayload(pdB.Payload)
		pdB.Payload["service_id"] = "P999"
		pdB.Payload["provider_object_id"] = "P999"

		ogA := pdServiceEnvelope()
		ogA.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		ogA.FactID = "f-og-a"
		ogA.Payload = clonePayload(ogA.Payload)
		ogA.Payload["provider"] = "opsgenie"

		gotA, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), pdB, pdServiceEnvelope(), ogA},
		})
		if err != nil {
			t.Fatalf("order A error = %v", err)
		}
		gotB, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), ogA, pdServiceEnvelope(), pdB},
		})
		if err != nil {
			t.Fatalf("order B error = %v", err)
		}
		if !reflect.DeepEqual(gotA, gotB) {
			t.Fatalf("multi-provider/service order differed:\nA=%#v\nB=%#v", gotA, gotB)
		}
		if len(gotA[0].Observed) != 3 {
			t.Fatalf("len(Observed) = %d, want 3", len(gotA[0].Observed))
		}
		if gotA[0].Observed[0].FactID != "f-og-a" || gotA[0].Observed[1].FactID != "f-svc" || gotA[0].Observed[2].FactID != "f-pd-b" {
			t.Fatalf("unexpected deterministic order: [%s, %s, %s]",
				gotA[0].Observed[0].FactID, gotA[0].Observed[1].FactID, gotA[0].Observed[2].FactID)
		}
	})
}

func TestExtractPagerDutyTopologyRowsMultiProviderSameIDsStayDistinct(t *testing.T) {
	t.Parallel()

	legacyHash := func(label, id string) string {
		sum := sha256.Sum256([]byte(label + "|pagerduty|" + id))
		return hex.EncodeToString(sum[:])
	}
	if got, want := pagerdutyNodeUID(topologyLabelPagerDutyService, "", "P123"), legacyHash(topologyLabelPagerDutyService, "P123"); got != want {
		t.Fatalf("blank provider UID = %q, want legacy hash %q", got, want)
	}
	if got, want := pagerdutyNodeUID(topologyLabelPagerDutyService, " PagerDuty ", "P123"), legacyHash(topologyLabelPagerDutyService, "P123"); got != want {
		t.Fatalf("pagerduty UID = %q, want legacy hash %q", got, want)
	}

	pdSvc := pdServiceEnvelope()
	pdPol := pdPolicyEnvelope()
	pdSched := pdScheduleEnvelope()
	pdDep := pdEnvelope("f-pd-dep", factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind, map[string]any{
		"provider":              "pagerduty",
		"dependency_id":         "DEP1",
		"dependent_service_id":  "P123",
		"supporting_service_id": "P123",
	})
	pdInc := pdIncidentEnvelope()

	ogSvc := pdServiceEnvelope()
	ogSvc.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
	ogSvc.FactID = "f-og-svc"
	ogSvc.Payload = clonePayload(ogSvc.Payload)
	ogSvc.Payload["provider"] = "opsgenie"
	ogSvc.Payload["name"] = "OpsGenie Checkout API"

	ogPol := pdPolicyEnvelope()
	ogPol.FactKind = factsincident.IncidentRoutingObservedEscalationPolicyFactKind
	ogPol.FactID = "f-og-pol"
	ogPol.Payload = clonePayload(ogPol.Payload)
	ogPol.Payload["provider"] = "opsgenie"
	ogPol.Payload["name"] = "OpsGenie Escalation"

	ogSched := pdScheduleEnvelope()
	ogSched.FactKind = factsincident.IncidentRoutingObservedScheduleFactKind
	ogSched.FactID = "f-og-sched"
	ogSched.Payload = clonePayload(ogSched.Payload)
	ogSched.Payload["provider"] = "opsgenie"
	ogSched.Payload["name"] = "OpsGenie On-Call"

	ogDep := pdEnvelope("f-og-dep", factsincident.IncidentRoutingObservedServiceDependencyFactKind, map[string]any{
		"provider":              "opsgenie",
		"dependency_id":         "DEP1",
		"dependent_service_id":  "P123",
		"supporting_service_id": "P123",
	})

	ogInc := pdIncidentEnvelope()
	ogInc.FactID = "f-og-inc"
	ogInc.Payload = clonePayload(ogInc.Payload)
	ogInc.Payload["provider"] = "opsgenie"
	ogInc.Payload["title"] = "OpsGenie 5xx spike"

	nodes, edges, tally, quarantined, err := ExtractPagerDutyTopologyRows(
		nil,
		[]facts.Envelope{pdSvc, pdPol, pdSched, pdDep, pdInc, ogSvc, ogPol, ogSched, ogDep, ogInc},
	)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0", len(quarantined))
	}
	if tally.ambiguous != 0 {
		t.Fatalf("tally.ambiguous = %d, want 0 (different providers sharing IDs must not collide)", tally.ambiguous)
	}

	services := pdFindNodes(nodes, topologyLabelPagerDutyService)
	if len(services) != 2 {
		t.Fatalf("service nodes = %d, want 2 (pagerduty + opsgenie)", len(services))
	}
	if services[0]["uid"] == services[1]["uid"] {
		t.Fatalf("pagerduty and opsgenie services collided on uid %q", services[0]["uid"])
	}
	byProvider := map[string]map[string]any{}
	for _, svc := range services {
		byProvider[svc["provider"].(string)] = svc
	}
	if got, want := byProvider["pagerduty"]["uid"], legacyHash(topologyLabelPagerDutyService, "P123"); got != want {
		t.Fatalf("pagerduty service uid = %v, want legacy hash %q", got, want)
	}
	if byProvider["opsgenie"]["uid"] == legacyHash(topologyLabelPagerDutyService, "P123") {
		t.Fatalf("opsgenie service uid must differ from legacy pagerduty hash")
	}

	if got := len(pdFindNodes(nodes, topologyLabelEscalationPolicy)); got != 2 {
		t.Fatalf("escalation policy nodes = %d, want 2", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelOnCallSchedule)); got != 2 {
		t.Fatalf("schedule nodes = %d, want 2", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelIncident)); got != 2 {
		t.Fatalf("incident nodes = %d, want 2", got)
	}
	if got := len(pdFindEdges(edges, "ESCALATES_VIA")); got != 2 {
		t.Fatalf("ESCALATES_VIA edges = %d, want 2", got)
	}
	if got := len(pdFindEdges(edges, "ROUTES_TO_SCHEDULE")); got != 2 {
		t.Fatalf("ROUTES_TO_SCHEDULE edges = %d, want 2", got)
	}
	if got := len(pdFindEdges(edges, "DEPENDS_ON_SERVICE")); got != 2 {
		t.Fatalf("DEPENDS_ON_SERVICE edges = %d, want 2", got)
	}
	if got := len(pdFindEdges(edges, "AFFECTS_SERVICE")); got != 2 {
		t.Fatalf("AFFECTS_SERVICE edges = %d, want 2", got)
	}
}

func TestExtractPagerDutyTopologyRowsCanonicalUnsupportedMajorAttributesCanonicalKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
		env      func() facts.Envelope
	}{
		{
			name:     "observed_service",
			factKind: factsincident.IncidentRoutingObservedServiceFactKind,
			env:      pdServiceEnvelope,
		},
		{
			name:     "observed_escalation_policy",
			factKind: factsincident.IncidentRoutingObservedEscalationPolicyFactKind,
			env:      pdPolicyEnvelope,
		},
		{
			name:     "observed_schedule",
			factKind: factsincident.IncidentRoutingObservedScheduleFactKind,
			env:      pdScheduleEnvelope,
		},
		{
			name:     "observed_service_dependency",
			factKind: factsincident.IncidentRoutingObservedServiceDependencyFactKind,
			env: func() facts.Envelope {
				return pdEnvelope("f-canon-dep-v2", factsincident.IncidentRoutingObservedServiceDependencyFactKind, map[string]any{
					"provider":              "pagerduty",
					"dependency_id":         "DEP1",
					"dependent_service_id":  "P123",
					"supporting_service_id": "P123",
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := tc.env()
			env.FactKind = tc.factKind
			env.SchemaVersion = "2.0.0"

			_, _, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{env})
			if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
				t.Fatalf("ExtractPagerDutyTopologyRows() err = %v, want ErrUnsupportedSchemaMajor", err)
			}
			var decErr *factschema.DecodeError
			if !errors.As(err, &decErr) {
				t.Fatalf("err %T does not unwrap to *factschema.DecodeError", err)
			}
			if decErr.FactKind != tc.factKind {
				t.Fatalf("DecodeError.FactKind = %q, want %q", decErr.FactKind, tc.factKind)
			}
		})
	}
}

func TestBuildIncidentRoutingEvidenceInputsCanonicalOnlyAndDecodeFailures(t *testing.T) {
	t.Parallel()

	t.Run("canonical_only_valid", func(t *testing.T) {
		t.Parallel()

		canonical := pdServiceEnvelope()
		canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canonical.FactID = "f-canon-only"

		inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), canonical},
		})
		if err != nil {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() error = %v", err)
		}
		if len(quarantined) != 0 {
			t.Fatalf("quarantined = %d, want 0", len(quarantined))
		}
		if len(inputs) != 1 || len(inputs[0].Observed) != 1 {
			t.Fatalf("inputs = %+v, want 1 incident with 1 observed service", inputs)
		}
	})

	t.Run("canonical_malformed_quarantined", func(t *testing.T) {
		t.Parallel()

		malformed := pdEnvelope("f-canon-bad", factsincident.IncidentRoutingObservedServiceFactKind, map[string]any{
			"provider": "pagerduty",
		})
		inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), malformed},
		})
		if err != nil {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() error = %v", err)
		}
		if len(quarantined) != 1 || quarantined[0].FactID != "f-canon-bad" {
			t.Fatalf("quarantined = %+v, want 1 entry for f-canon-bad", quarantined)
		}
		if len(inputs) != 1 || len(inputs[0].Observed) != 0 {
			t.Fatalf("inputs = %+v, want 1 incident with 0 observed services", inputs)
		}
	})

	t.Run("canonical_unsupported_major_fatal", func(t *testing.T) {
		t.Parallel()

		v2 := pdServiceEnvelope()
		v2.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		v2.FactID = "f-canon-v2"
		v2.SchemaVersion = "2.0.0"

		_, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), v2},
		})
		if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() err = %v, want ErrUnsupportedSchemaMajor", err)
		}
		var decErr *factschema.DecodeError
		if !errors.As(err, &decErr) {
			t.Fatalf("err %T does not unwrap to *factschema.DecodeError", err)
		}
		if decErr.FactKind != factsincident.IncidentRoutingObservedServiceFactKind {
			t.Fatalf("DecodeError.FactKind = %q, want %q", decErr.FactKind, factsincident.IncidentRoutingObservedServiceFactKind)
		}
	})
}
