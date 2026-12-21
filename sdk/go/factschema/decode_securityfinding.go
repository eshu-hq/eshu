// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

// DecodeCloudSecurityFinding decodes env.Payload into the latest
// securityfindingv1.CloudSecurityFinding struct for the
// "cloud_security_finding" fact kind, dispatching on env.SchemaVersion major
// per Contract System v1 §3.2 and strictly validating required strings, closed
// enums, numeric bounds, and RFC3339 timestamps. Callers receive either the
// validated struct or a classified *DecodeError; they must never substitute a
// zero-value struct on error.
func DecodeCloudSecurityFinding(env Envelope) (securityfindingv1.CloudSecurityFinding, error) {
	finding, err := decodeLatestMajor[securityfindingv1.CloudSecurityFinding](FactKindCloudSecurityFinding, env)
	if err != nil {
		return securityfindingv1.CloudSecurityFinding{}, err
	}
	if err := validateCloudSecurityFinding(finding); err != nil {
		return securityfindingv1.CloudSecurityFinding{}, err
	}
	return finding, nil
}

// EncodeCloudSecurityFinding marshals a securityfindingv1.CloudSecurityFinding
// into the map[string]any payload shape an Envelope carries. It is the inverse
// of DecodeCloudSecurityFinding for schema-version-1 payloads.
func EncodeCloudSecurityFinding(finding securityfindingv1.CloudSecurityFinding) (map[string]any, error) {
	return encodeDirectPayload(finding)
}

func validateCloudSecurityFinding(f securityfindingv1.CloudSecurityFinding) error {
	requiredStrings := []struct {
		field string
		value string
	}{
		{"provider", f.Provider},
		{"source_service", f.SourceService},
		{"account_id", f.AccountID},
		{"region", f.Region},
		{"finding_id", f.FindingID},
		{"dedup_key", f.DedupKey},
		{"finding_type", f.FindingType},
		{"severity_label", f.SeverityLabel},
		{"record_state", f.RecordState},
	}
	for _, req := range requiredStrings {
		if strings.TrimSpace(req.value) == "" {
			return invalidSecurityFindingFieldError(req.field, errors.New("must be non-empty"))
		}
	}

	if err := validateSecurityFindingEnum("severity_label", f.SeverityLabel, isValidSeverityLabel); err != nil {
		return err
	}
	if err := validateSecurityFindingEnum("record_state", f.RecordState, isValidRecordState); err != nil {
		return err
	}
	if f.Category != nil {
		if err := validateSecurityFindingEnum("category", *f.Category, isValidFindingCategory); err != nil {
			return err
		}
	}
	if f.WorkflowStatus != nil {
		if err := validateSecurityFindingEnum("workflow_status", *f.WorkflowStatus, isValidWorkflowStatus); err != nil {
			return err
		}
	}

	if f.SeverityScore != nil {
		score := *f.SeverityScore
		if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 100 {
			return invalidSecurityFindingFieldError("severity_score", fmt.Errorf("must be between 0 and 100, got %v", score))
		}
	}
	if f.EPSSScore != nil {
		score := *f.EPSSScore
		if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 1 {
			return invalidSecurityFindingFieldError("epss_score", fmt.Errorf("must be between 0 and 1, got %v", score))
		}
	}
	if f.EventCount != nil && *f.EventCount < 0 {
		return invalidSecurityFindingFieldError("event_count", fmt.Errorf("must be non-negative, got %d", *f.EventCount))
	}
	if f.ArchivedCount != nil && *f.ArchivedCount < 0 {
		return invalidSecurityFindingFieldError("archived_count", fmt.Errorf("must be non-negative, got %d", *f.ArchivedCount))
	}
	if err := validateOptionalRFC3339("first_seen_at", f.FirstSeenAt); err != nil {
		return err
	}
	if err := validateOptionalRFC3339("last_seen_at", f.LastSeenAt); err != nil {
		return err
	}
	return nil
}

func validateSecurityFindingEnum(field, value string, valid func(string) bool) error {
	if !valid(value) {
		return invalidSecurityFindingFieldError(field, fmt.Errorf("invalid value %q", value))
	}
	return nil
}

func validateOptionalRFC3339(field string, raw *string) error {
	if raw == nil {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, *raw); err != nil {
		return invalidSecurityFindingFieldError(field, fmt.Errorf("must be RFC3339 timestamp: %w", err))
	}
	return nil
}

func invalidSecurityFindingFieldError(field string, err error) *DecodeError {
	return &DecodeError{
		FactKind:       FactKindCloudSecurityFinding,
		Classification: ClassificationInputInvalid,
		Field:          field,
		Err:            fmt.Errorf("field %q: %w", field, err),
	}
}

func isValidSeverityLabel(v string) bool {
	switch v {
	case securityfindingv1.SeverityLabelCritical,
		securityfindingv1.SeverityLabelHigh,
		securityfindingv1.SeverityLabelMedium,
		securityfindingv1.SeverityLabelLow,
		securityfindingv1.SeverityLabelInformational:
		return true
	default:
		return false
	}
}

func isValidRecordState(v string) bool {
	switch v {
	case securityfindingv1.RecordStateActive,
		securityfindingv1.RecordStateArchived:
		return true
	default:
		return false
	}
}

func isValidFindingCategory(v string) bool {
	switch v {
	case securityfindingv1.CategoryThreat,
		securityfindingv1.CategoryPosture,
		securityfindingv1.CategoryVulnerability,
		securityfindingv1.CategoryHealth:
		return true
	default:
		return false
	}
}

func isValidWorkflowStatus(v string) bool {
	switch v {
	case securityfindingv1.WorkflowStatusNew,
		securityfindingv1.WorkflowStatusNotified,
		securityfindingv1.WorkflowStatusSuppressed,
		securityfindingv1.WorkflowStatusResolved:
		return true
	default:
		return false
	}
}
