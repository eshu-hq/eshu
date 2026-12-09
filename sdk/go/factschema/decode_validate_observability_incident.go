// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	incidentv1 "github.com/eshu-hq/eshu/sdk/go/factschema/incident/v1"
	observabilityv1 "github.com/eshu-hq/eshu/sdk/go/factschema/observability/v1"
)

func invalidFieldDecodeError(factKind, field string, err error) *DecodeError {
	return &DecodeError{
		FactKind:       factKind,
		Classification: ClassificationInputInvalid,
		// Field must be set, not only named in Err: the reducer's per-fact
		// dead letter reads DecodeError.Field as its missing_field, so an
		// unset Field would log and persist an anonymous quarantine.
		Field: field,
		Err:   fmt.Errorf("field %q: %w", field, err),
	}
}

func validateRequiredNonBlank(factKind, field, value string) error {
	if strings.TrimSpace(value) == "" {
		return invalidFieldDecodeError(factKind, field, errors.New("must be non-empty"))
	}
	return nil
}

func validateOptionalTimestamp(factKind, field string, raw *string, allowEmpty bool) error {
	if raw == nil {
		return nil
	}
	if allowEmpty && *raw == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, *raw); err != nil {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be RFC3339 timestamp: %w", err))
	}
	return nil
}

func validateNonNegativeInt(factKind, field string, v *int) error {
	if v != nil && *v < 0 {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be non-negative, got %d", *v))
	}
	return nil
}

func validatePositiveInt(factKind, field string, v *int) error {
	if v != nil && *v <= 0 {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be positive, got %d", *v))
	}
	return nil
}

func validateNonNegativeInt64(factKind, field string, v *int64) error {
	if v != nil && *v < 0 {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be non-negative, got %d", *v))
	}
	return nil
}

func validatePositiveInt64(factKind, field string, v *int64) error {
	if v != nil && *v <= 0 {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be positive, got %d", *v))
	}
	return nil
}

func validateNonNegativeFloat64(factKind, field string, v *float64) error {
	if v == nil {
		return nil
	}
	n := *v
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be finite, got %v", n))
	}
	if n < 0 {
		return invalidFieldDecodeError(factKind, field, fmt.Errorf("must be non-negative, got %v", n))
	}
	return nil
}

func validateLabelValueSets(factKind, field string, sets []observabilityv1.LabelValueSet) error {
	for i, set := range sets {
		if strings.TrimSpace(set.Name) == "" {
			return invalidFieldDecodeError(factKind, fmt.Sprintf("%s[%d].name", field, i), errors.New("must be non-empty"))
		}
	}
	return nil
}

func validateObservabilityObservedDashboard(d observabilityv1.ObservedDashboard) error {
	if err := validateNonNegativeInt(FactKindObservabilityObservedDashboard, "panel_count", d.PanelCount); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityObservedDashboard, "updated_at", d.UpdatedAt, true); err != nil {
		return err
	}
	return validateLabelValueSets(FactKindObservabilityObservedDashboard, "referenced_labels", d.ReferencedLabels)
}

func validateObservabilityObservedRule(r observabilityv1.ObservedRule) error {
	if err := validateNonNegativeInt(FactKindObservabilityObservedRule, "active_alert_count", r.ActiveAlertCount); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityObservedRule, "updated_at", r.UpdatedAt, true); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityObservedRule, "last_evaluation_at", r.LastEvaluationAt, true); err != nil {
		return err
	}
	return validateLabelValueSets(FactKindObservabilityObservedRule, "referenced_labels", r.ReferencedLabels)
}

func validateObservabilityObservedTarget(t observabilityv1.ObservedTarget) error {
	return validateLabelValueSets(FactKindObservabilityObservedTarget, "discovered_label_values", t.DiscoveredLabelValues)
}

func validateObservabilityObservedLogSignal(s observabilityv1.ObservedLogSignal) error {
	if err := validateNonNegativeInt64(FactKindObservabilityObservedLogSignal, "volume_bytes", s.VolumeBytes); err != nil {
		return err
	}
	if err := validateNonNegativeInt64(FactKindObservabilityObservedLogSignal, "volume_streams", s.VolumeStreams); err != nil {
		return err
	}
	if err := validateNonNegativeInt64(FactKindObservabilityObservedLogSignal, "volume_entries", s.VolumeEntries); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityObservedLogSignal, "last_seen_at", s.LastSeenAt, true); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityObservedLogSignal, "last_evaluation_at", s.LastEvaluationAt, true); err != nil {
		return err
	}
	return validateLabelValueSets(FactKindObservabilityObservedLogSignal, "discovered_label_values", s.DiscoveredLabelValues)
}

func validateObservabilityObservedTraceSignal(s observabilityv1.ObservedTraceSignal) error {
	return validateLabelValueSets(FactKindObservabilityObservedTraceSignal, "discovered_tag_values", s.DiscoveredTagValues)
}

func validateObservabilityContactPoint(c observabilityv1.ContactPoint) error {
	if err := validateRequiredNonBlank(FactKindObservabilityContactPoint, "source_instance_id", c.SourceInstanceID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(FactKindObservabilityContactPoint, "contact_point_uid", c.ContactPointUID); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityContactPoint, "updated_at", c.UpdatedAt, false); err != nil {
		return err
	}
	return validateOptionalTimestamp(FactKindObservabilityContactPoint, "observed_at", c.ObservedAt, false)
}

func validateObservabilityActiveAlert(a observabilityv1.ActiveAlert) error {
	if err := validateRequiredNonBlank(FactKindObservabilityActiveAlert, "source_instance_id", a.SourceInstanceID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(FactKindObservabilityActiveAlert, "alert_uid", a.AlertUID); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityActiveAlert, "active_at", a.ActiveAt, false); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(FactKindObservabilityActiveAlert, "updated_at", a.UpdatedAt, false); err != nil {
		return err
	}
	return validateOptionalTimestamp(FactKindObservabilityActiveAlert, "observed_at", a.ObservedAt, false)
}

func validateObservabilityServiceGraphEdge(e observabilityv1.ServiceGraphEdge) error {
	if err := validateRequiredNonBlank(FactKindObservabilityServiceGraphEdge, "source_instance_id", e.SourceInstanceID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(FactKindObservabilityServiceGraphEdge, "client_service", e.ClientService); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(FactKindObservabilityServiceGraphEdge, "server_service", e.ServerService); err != nil {
		return err
	}
	if err := validateNonNegativeFloat64(FactKindObservabilityServiceGraphEdge, "request_rate", e.RequestRate); err != nil {
		return err
	}
	if err := validateNonNegativeFloat64(FactKindObservabilityServiceGraphEdge, "error_rate", e.ErrorRate); err != nil {
		return err
	}
	if err := validateNonNegativeInt64(FactKindObservabilityServiceGraphEdge, "request_count", e.RequestCount); err != nil {
		return err
	}
	if err := validateNonNegativeInt64(FactKindObservabilityServiceGraphEdge, "error_count", e.ErrorCount); err != nil {
		return err
	}
	if err := validateNonNegativeFloat64(FactKindObservabilityServiceGraphEdge, "p95_latency_ms", e.P95LatencyMs); err != nil {
		return err
	}
	if err := validatePositiveInt64(FactKindObservabilityServiceGraphEdge, "window_seconds", e.WindowSeconds); err != nil {
		return err
	}
	return validateOptionalTimestamp(FactKindObservabilityServiceGraphEdge, "observed_at", e.ObservedAt, false)
}

func validateIncidentRecord(r incidentv1.IncidentRecord) error {
	return validateNonNegativeInt(FactKindIncidentRecord, "alert_count", r.AlertCount)
}

func validateIncidentRoutingObservedPagerDutyEscalationPolicy(p incidentv1.ObservedPagerDutyEscalationPolicy) error {
	const kind = FactKindIncidentRoutingObservedPagerDutyEscalationPolicy
	if err := validateRequiredNonBlank(kind, "provider", p.Provider); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "policy_id", p.PolicyID); err != nil {
		return err
	}
	if err := validateNonNegativeInt(kind, "num_loops", p.NumLoops); err != nil {
		return err
	}
	for i, rule := range p.Rules {
		if err := validateNonNegativeInt(kind, fmt.Sprintf("rules[%d].escalation_delay_in_minutes", i), rule.EscalationDelayInMinutes); err != nil {
			return err
		}
	}
	return validateOptionalTimestamp(kind, "observed_at", p.ObservedAt, false)
}

func validateIncidentRoutingObservedPagerDutySchedule(s incidentv1.ObservedPagerDutySchedule) error {
	const kind = FactKindIncidentRoutingObservedPagerDutySchedule
	if err := validateRequiredNonBlank(kind, "provider", s.Provider); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "schedule_id", s.ScheduleID); err != nil {
		return err
	}
	for i, entry := range s.CurrentOnCalls {
		if err := validatePositiveInt(kind, fmt.Sprintf("current_on_calls[%d].escalation_level", i), entry.EscalationLevel); err != nil {
			return err
		}
		if err := validateOptionalTimestamp(kind, fmt.Sprintf("current_on_calls[%d].start", i), entry.Start, false); err != nil {
			return err
		}
		if err := validateOptionalTimestamp(kind, fmt.Sprintf("current_on_calls[%d].end", i), entry.End, false); err != nil {
			return err
		}
	}
	return validateOptionalTimestamp(kind, "observed_at", s.ObservedAt, false)
}

func validateIncidentRoutingObservedPagerDutyServiceDependency(d incidentv1.ObservedPagerDutyServiceDependency) error {
	const kind = FactKindIncidentRoutingObservedPagerDutyServiceDependency
	if err := validateRequiredNonBlank(kind, "provider", d.Provider); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "dependency_id", d.DependencyID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "dependent_service_id", d.DependentServiceID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "supporting_service_id", d.SupportingServiceID); err != nil {
		return err
	}
	return validateOptionalTimestamp(kind, "observed_at", d.ObservedAt, false)
}

func validateIncidentAlert(a incidentv1.IncidentAlert) error {
	const kind = FactKindIncidentAlert
	if err := validateRequiredNonBlank(kind, "provider", a.Provider); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "alert_id", a.AlertID); err != nil {
		return err
	}
	if err := validateRequiredNonBlank(kind, "incident_id", a.IncidentID); err != nil {
		return err
	}
	if err := validateOptionalTimestamp(kind, "created_at", a.CreatedAt, false); err != nil {
		return err
	}
	return validateOptionalTimestamp(kind, "observed_at", a.ObservedAt, false)
}
