// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"fmt"
	"strings"
)

// IncidentRoutingDeclaredEvidence is Terraform-source intended PagerDuty
// routing evidence from a PagerDutyDeclaration content entity.
type IncidentRoutingDeclaredEvidence struct {
	EntityID              string
	RepoID                string
	RelativePath          string
	EntityName            string
	DeclarationKind       string
	SourceClass           string
	Outcome               string
	ServiceName           string
	ServiceNameResolution string
	EscalationPolicy      string
	Environment           string
	Workspace             string
	RedactionState        string
	UnsupportedReason     string
	DuplicateServiceName  bool
	StartLine             int
}

// IncidentRoutingRawEvidence is the raw, undecoded incident-routing evidence
// for one scope generation as the storage loader hands it to the reducer.
type IncidentRoutingRawEvidence[E any] struct {
	Facts    []E
	Declared []IncidentRoutingDeclaredEvidence
}

// DecodeIncidentRoutingDeclaredEvidence maps one content_entities
// PagerDutyDeclaration row — its scanned columns plus its metadata map — into
// the declared-evidence model.
func DecodeIncidentRoutingDeclaredEvidence(
	entityID string,
	repoID string,
	relativePath string,
	entityName string,
	startLine int,
	metadata map[string]any,
) IncidentRoutingDeclaredEvidence {
	return IncidentRoutingDeclaredEvidence{
		EntityID:              entityID,
		RepoID:                repoID,
		RelativePath:          relativePath,
		EntityName:            entityName,
		DeclarationKind:       declaredEvidenceString(metadata, "declaration_kind"),
		SourceClass:           declaredEvidenceString(metadata, "source_class"),
		Outcome:               declaredEvidenceString(metadata, "outcome"),
		ServiceName:           declaredEvidenceString(metadata, "service_name"),
		ServiceNameResolution: declaredEvidenceString(metadata, "service_name_resolution"),
		EscalationPolicy:      declaredEvidenceString(metadata, "escalation_policy"),
		Environment:           declaredEvidenceString(metadata, "environment"),
		Workspace:             declaredEvidenceString(metadata, "workspace"),
		RedactionState:        declaredEvidenceString(metadata, "redaction_state"),
		UnsupportedReason:     declaredEvidenceString(metadata, "unsupported_reason"),
		DuplicateServiceName:  declaredEvidenceBool(metadata, "duplicate_service_name"),
		StartLine:             startLine,
	}
}

func declaredEvidenceString(metadata map[string]any, key string) string {
	value, ok := metadata[key]
	if !ok || value == nil {
		return ""
	}
	if typed, ok := value.(string); ok {
		return strings.TrimSpace(typed)
	}
	return strings.TrimSpace(fmt.Sprintf("%v", value))
}

func declaredEvidenceBool(metadata map[string]any, key string) bool {
	value, ok := metadata[key]
	if !ok || value == nil {
		return false
	}
	typed, ok := value.(bool)
	return ok && typed
}

// AppliedPagerDutyServiceRouting is one durable applied PagerDuty service
// routing fact, as read from the incident_routing.applied_pagerduty_resource
// fact store.
type AppliedPagerDutyServiceRouting struct {
	FactID           string
	StableFactKey    string
	ProviderObjectID string
	NameFingerprint  string
	BackendKind      string
	LocatorHash      string
	ProviderIDExact  bool
}

// BackendRepositoryResolution is the durable outcome of resolving one Terraform
// backend locator to its owning config repository.
type BackendRepositoryResolution struct {
	RepositoryID string
	Ambiguous    bool
}

// IncidentURL is one active incident.record fact's identity and sanitized URL.
type IncidentURL struct {
	ProviderIncidentID string
	URL                string
}
