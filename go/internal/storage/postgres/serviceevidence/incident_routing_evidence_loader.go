// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceevidence

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	incident "github.com/eshu-hq/eshu/go/internal/contract/incident"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// SeedFactLister loads one scope generation's source facts filtered by fact
// kind. Root storage/postgres.FactStore satisfies it directly.
type SeedFactLister interface {
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
}

// IncidentRoutingEvidenceLoader loads the raw incident-context and routing
// facts via SeedFactLister plus declared PagerDuty routing evidence from
// content_entities for PagerDuty incident-routing graph materialization.
type IncidentRoutingEvidenceLoader struct {
	database   db.Queryer
	seedLister SeedFactLister
}

// NewIncidentRoutingEvidenceLoader binds the incident-routing evidence loader.
func NewIncidentRoutingEvidenceLoader(
	database db.Queryer,
	seedLister SeedFactLister,
) IncidentRoutingEvidenceLoader {
	return IncidentRoutingEvidenceLoader{
		database:   database,
		seedLister: seedLister,
	}
}

const listIncidentRoutingDeclaredEvidenceQuery = `
SELECT
    entity_id,
    repo_id,
    relative_path,
    entity_name,
    start_line,
    metadata
FROM content_entities
WHERE entity_type = 'PagerDutyDeclaration'
  AND metadata->>'source_class' = 'declared'
  AND lower(coalesce(metadata->>'service_name', '')) = ANY($1::text[])
ORDER BY repo_id ASC, relative_path ASC, start_line ASC, entity_id ASC
`

// LoadIncidentRoutingRawEvidence implements incident.IncidentRoutingEvidenceLoader
// for PagerDuty incident-routing graph materialization. It returns the RAW
// incident-context and incident-routing fact envelopes (payloads undecoded, for
// the reducer to decode through the typed contracts seam) plus the declared
// PagerDuty routing evidence read from content_entities metadata.
//
// The declared read needs a bounded service-name allowlist, derived here by
// peeking at the incident.record facts' service summaries. That peek is only a
// query bound, never authoritative correlation truth: the reducer re-matches
// declared candidates against the DECODED incident service name, so a missing or
// malformed service summary here can only narrow the declared candidate set,
// never invent a wrong correlation. The fact payloads themselves are handed back
// undecoded so a malformed required field surfaces as a per-fact input_invalid
// dead-letter in the reducer, not a silent empty read here.
func (l IncidentRoutingEvidenceLoader) LoadIncidentRoutingRawEvidence(
	ctx context.Context,
	scopeID string,
	generationID string,
) (incident.IncidentRoutingRawEvidence[facts.Envelope], error) {
	if l.seedLister == nil {
		return incident.IncidentRoutingRawEvidence[facts.Envelope]{}, fmt.Errorf("incident routing seed fact lister is required")
	}
	// The repository kind rides along only so the reducer can detect a git
	// delta generation (delta_generation on the repository fact) and skip
	// read-model pruning for it; the routing builders ignore it.
	factKinds := append(
		[]string{factsincident.IncidentRecordFactKind, factsincident.IncidentAlertFactKind, factload.FactKindRepository},
		factsincident.IncidentRoutingFactKinds()...,
	)
	envelopes, err := l.seedLister.ListFactsByKind(ctx, scopeID, generationID, factKinds)
	if err != nil {
		return incident.IncidentRoutingRawEvidence[facts.Envelope]{}, err
	}

	serviceNames := incidentRoutingServiceNameAllowlistFromEnvelopes(envelopes)
	if len(serviceNames) == 0 {
		// No incident.record anchor with a service name: no declared read. The
		// reducer builds no packets without an incident anchor, so return the
		// (possibly non-empty) envelopes without the declaration round trip.
		return incident.IncidentRoutingRawEvidence[facts.Envelope]{Facts: envelopes}, nil
	}

	declared, err := l.loadIncidentRoutingDeclaredEvidence(ctx, serviceNames)
	if err != nil {
		return incident.IncidentRoutingRawEvidence[facts.Envelope]{}, err
	}

	return incident.IncidentRoutingRawEvidence[facts.Envelope]{
		Facts:    envelopes,
		Declared: declared,
	}, nil
}

func (l IncidentRoutingEvidenceLoader) loadIncidentRoutingDeclaredEvidence(
	ctx context.Context,
	serviceNames []string,
) ([]incident.IncidentRoutingDeclaredEvidence, error) {
	if len(serviceNames) == 0 {
		return nil, nil
	}
	if l.database == nil {
		return nil, fmt.Errorf("incident routing declaration database is required")
	}

	rows, err := l.database.QueryContext(ctx, listIncidentRoutingDeclaredEvidenceQuery, serviceNames)
	if err != nil {
		return nil, fmt.Errorf("list incident routing declared evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]incident.IncidentRoutingDeclaredEvidence, 0)
	for rows.Next() {
		var entityID, repoID, relativePath, entityName string
		var startLine int
		var metadataBytes []byte
		if err := rows.Scan(
			&entityID,
			&repoID,
			&relativePath,
			&entityName,
			&startLine,
			&metadataBytes,
		); err != nil {
			return nil, fmt.Errorf("scan incident routing declared evidence: %w", err)
		}
		var metadata map[string]any
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, fmt.Errorf("decode incident routing declared evidence metadata: %w", err)
		}
		// The metadata-to-Declared field mapping lives in exactly one place:
		// incident.DecodeIncidentRoutingDeclaredEvidence. The loader scans
		// columns and JSON here (storage concerns) and decodes through that
		// shared seam, so offline guards prove the same mapping production
		// reads. The SQL above is untouched.
		out = append(out, incident.DecodeIncidentRoutingDeclaredEvidence(
			entityID,
			repoID,
			relativePath,
			entityName,
			startLine,
			metadata,
		))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incident routing declared evidence: %w", err)
	}
	return out, nil
}

// incidentRoutingServiceNameAllowlistFromEnvelopes derives the bounded,
// lowercased service-name allowlist for the declared-evidence query by peeking at
// the incident.record facts' service summaries. This is deliberately a raw peek,
// not a typed decode: the allowlist is only a query bound (which declared rows to
// read), never authoritative correlation truth, and the reducer re-matches
// declared candidates against the DECODED incident service name. Reading a
// malformed or missing service summary here can only narrow the candidate set, so
// there is no accuracy hazard in reading it without the dead-letter apparatus.
// Tombstoned facts are excluded, matching the reducer's decode-side skip.
func incidentRoutingServiceNameAllowlistFromEnvelopes(envelopes []facts.Envelope) []string {
	seen := make(map[string]struct{})
	for _, envelope := range envelopes {
		if envelope.IsTombstone || envelope.FactKind != factsincident.IncidentRecordFactKind {
			continue
		}
		service := incidentRoutingPayloadMap(envelope.Payload, "service")
		serviceName := strings.ToLower(incidentRoutingPayloadString(service, "summary"))
		if serviceName == "" {
			continue
		}
		seen[serviceName] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for serviceName := range seen {
		out = append(out, serviceName)
	}
	sort.Strings(out)
	return out
}

func incidentRoutingPayloadString(payload map[string]any, key string) string {
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	if typed, ok := value.(string); ok {
		return strings.TrimSpace(typed)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func incidentRoutingPayloadMap(payload map[string]any, key string) map[string]any {
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	typed, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return typed
}
