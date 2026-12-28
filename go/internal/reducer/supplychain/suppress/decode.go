// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	vulnerabilitysuppressionv1 "github.com/eshu-hq/eshu-sdk/factschema/vulnerabilitysuppression/v1"
	environment "github.com/eshu-hq/eshu/go/internal/env/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// BuildVulnerabilitySuppressions decodes vulnerability.suppression fact
// envelopes into reducer-evaluation form. Envelopes of other fact kinds are
// ignored so callers can pass mixed fact batches without filtering first.
func BuildVulnerabilitySuppressions(
	envelopes []facts.Envelope,
) ([]VulnerabilitySuppression, []factdecode.QuarantinedFact, error) {
	out := make([]VulnerabilitySuppression, 0)
	var quarantined []factdecode.QuarantinedFact
	for _, envelope := range envelopes {
		if envelope.FactKind != chain.VulnerabilitySuppressionFactKind {
			continue
		}
		suppression, err := decodeVulnerabilitySuppression(envelope)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(envelope, err)
			if fatal != nil {
				return nil, quarantined, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		out = append(out, suppression)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].AuthoredAt.Equal(out[j].AuthoredAt) {
			return out[i].AuthoredAt.After(out[j].AuthoredAt)
		}
		return out[i].SuppressionID < out[j].SuppressionID
	})
	return out, quarantined, nil
}

func decodeVulnerabilitySuppression(envelope facts.Envelope) (VulnerabilitySuppression, error) {
	value, err := factschema.DecodeVulnerabilitySuppression(schemadecode.FactschemaEnvelope(envelope))
	if err != nil {
		return VulnerabilitySuppression{}, factdecode.NewFactDecodeError(factschema.FactKindVulnerabilitySuppression, err)
	}
	for field, raw := range map[string]string{
		"suppression_id": value.SuppressionID,
		"source":         value.Source,
		"justification":  value.Justification,
		"author":         value.Author,
		"authored_at":    value.AuthoredAt,
	} {
		if strings.TrimSpace(raw) == "" {
			return VulnerabilitySuppression{}, invalidVulnerabilitySuppressionField(field)
		}
	}
	if field := vulnerabilitySuppressionSourceJustificationInvalidField(value.Source, value.Justification); field != "" {
		return VulnerabilitySuppression{}, invalidVulnerabilitySuppressionField(field)
	}
	if !vulnerabilitySuppressionTypedScopeHasDiscoverableAnchor(value.Scope) {
		return VulnerabilitySuppression{}, invalidVulnerabilitySuppressionField("scope")
	}
	authoredAt, authoredPresent, authoredValid := parseSuppressionTime(value.AuthoredAt)
	if !authoredPresent || !authoredValid {
		return VulnerabilitySuppression{}, invalidVulnerabilitySuppressionField("authored_at")
	}
	expiresRaw := optionalSuppressionString(value.ExpiresAt)
	expiresAt, expiresPresent, expiresValid := parseSuppressionTime(expiresRaw)
	if strings.TrimSpace(value.Justification) == chain.VulnerabilitySuppressionJustificationIgnored &&
		!expiresPresent {
		return VulnerabilitySuppression{}, invalidVulnerabilitySuppressionField("expires_at")
	}
	return VulnerabilitySuppression{
		SuppressionID:        strings.TrimSpace(value.SuppressionID),
		Source:               strings.TrimSpace(value.Source),
		Justification:        strings.TrimSpace(value.Justification),
		Author:               strings.TrimSpace(value.Author),
		AuthoredAt:           authoredAt,
		ExpiresAt:            expiresAt,
		ExpiresAtRaw:         expiresRaw,
		ExpiresAtPresent:     expiresPresent,
		ExpiresAtParseFailed: expiresPresent && !expiresValid,
		Reason:               optionalSuppressionString(value.Reason),
		Scope:                decodeVulnerabilitySuppressionScope(value.Scope),
		EvidenceRef:          optionalSuppressionString(value.EvidenceRef),
		VEXDocumentID:        optionalSuppressionString(value.VEXDocumentID),
		VEXStatementID:       optionalSuppressionString(value.VEXStatementID),
	}, nil
}

func vulnerabilitySuppressionSourceJustificationInvalidField(source string, justification string) string {
	switch strings.TrimSpace(source) {
	case chain.VulnerabilitySuppressionSourceVEX:
		if strings.TrimSpace(justification) == chain.VulnerabilitySuppressionJustificationNotAffected {
			return ""
		}
	case chain.VulnerabilitySuppressionSourcePolicy:
		switch strings.TrimSpace(justification) {
		case chain.VulnerabilitySuppressionJustificationNotAffected,
			chain.VulnerabilitySuppressionJustificationAcceptedRisk,
			chain.VulnerabilitySuppressionJustificationFalsePositive,
			chain.VulnerabilitySuppressionJustificationIgnored:
			return ""
		}
	case chain.VulnerabilitySuppressionSourceProviderDismissal:
		if strings.TrimSpace(justification) == chain.VulnerabilitySuppressionJustificationProviderDismissed {
			return ""
		}
	default:
		return "source"
	}
	return "justification"
}

func decodeVulnerabilitySuppressionScope(
	value vulnerabilitysuppressionv1.Scope,
) VulnerabilitySuppressionScope {
	return VulnerabilitySuppressionScope{
		CVEID:         optionalSuppressionString(value.CVEID),
		AdvisoryID:    optionalSuppressionString(value.AdvisoryID),
		PackageID:     optionalSuppressionString(value.PackageID),
		PURL:          optionalSuppressionString(value.PURL),
		RepositoryID:  optionalSuppressionString(value.RepositoryID),
		SubjectDigest: optionalSuppressionString(value.SubjectDigest),
		EvidencePath:  cleanSuppressionStrings(value.EvidencePath),
		// Environment is canonicalized through the shared environment-alias
		// contract (environment.Canonical, go/internal/env/model, #5473)
		// at decode time -- not a local lowercase/trim -- so an operator
		// writing "production" matches a finding whose deployment evidence
		// already resolved to the canonical "prod" (#5466). WorkloadID and
		// ServiceID are opaque IDs with no alias table; they decode as-is.
		Environment: environment.Canonical(optionalSuppressionString(value.Environment)),
		WorkloadID:  optionalSuppressionString(value.WorkloadID),
		ServiceID:   optionalSuppressionString(value.ServiceID),
		// WorkloadID and ServiceID decode as-is (opaque ids, no alias
		// table); the explicit repository rides beside them for the
		// handle ladder.
		WorkloadRepositoryID: optionalSuppressionString(value.WorkloadRepositoryID),
	}
}

func invalidVulnerabilitySuppressionField(field string) error {
	return factdecode.NewFactDecodeError(
		factschema.FactKindVulnerabilitySuppression,
		&factschema.DecodeError{
			FactKind:       factschema.FactKindVulnerabilitySuppression,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
		},
	)
}

func optionalSuppressionString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func cleanSuppressionStrings(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

func vulnerabilitySuppressionTypedScopeHasDiscoverableAnchor(value vulnerabilitysuppressionv1.Scope) bool {
	return optionalSuppressionString(value.CVEID) != "" ||
		optionalSuppressionString(value.AdvisoryID) != "" ||
		optionalSuppressionString(value.PackageID) != "" ||
		optionalSuppressionString(value.PURL) != "" ||
		optionalSuppressionString(value.RepositoryID) != "" ||
		optionalSuppressionString(value.SubjectDigest) != ""
}

// parseSuppressionTime parses an RFC3339 timestamp from a fact payload and
// reports both whether the value was present and whether it parsed cleanly.
// Callers MUST distinguish "missing" from "invalid": treating an invalid
// timestamp as "no expiration" would silently extend a suppression past its
// intended end.
func parseSuppressionTime(raw string) (parsed time.Time, present, valid bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, true, false
	}
	return t.UTC(), true, true
}
