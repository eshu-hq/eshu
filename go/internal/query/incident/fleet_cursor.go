// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	fleetCursorVersion       = 1
	fleetCursorMaxLength     = 4096
	fleetCursorKindIncidents = "incidents"
	fleetCursorKindEntities  = "entities"
)

// errBadFleetCursor maps to 400: the cursor is malformed, from another version,
// from another endpoint, or was minted for different filter values.
var errBadFleetCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

type incidentFleetCursor struct {
	Version      int    `json:"v"`
	Kind         string `json:"k"`
	FilterDigest string `json:"f"`
	HasCreatedAt bool   `json:"hc"`
	CreatedAt    string `json:"c,omitempty"`
	IncidentID   string `json:"i"`
	Provider     string `json:"p"`
	ScopeID      string `json:"s"`
}

type entityFleetCursor struct {
	Version      int    `json:"v"`
	Kind         string `json:"k"`
	FilterDigest string `json:"f"`
	EntityKind   string `json:"ek"`
	Name         string `json:"n"`
	EntityID     string `json:"e"`
	ScopeID      string `json:"s"`
}

func incidentFilterDigest(m FleetIncidentMatch) string {
	var sinceStr, untilStr string
	if m.Since != nil {
		sinceStr = m.Since.UTC().Format(time.RFC3339Nano)
	}
	if m.Until != nil {
		untilStr = m.Until.UTC().Format(time.RFC3339Nano)
	}
	parts := []string{
		fleetCursorKindIncidents,
		m.Query,
		m.Provider,
		m.Status,
		m.Severity,
		m.Urgency,
		m.ServiceID,
		m.ServiceName,
		m.EscalationPolicyID,
		m.TeamID,
		m.ScopeID,
		sinceStr,
		untilStr,
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func entityFilterDigest(m FleetEntityMatch) string {
	parts := append([]string{fleetCursorKindEntities}, cleanFleetIDs(m.EntityKinds)...)
	parts = append(parts,
		"|",
		m.Query,
		m.EntityID,
		m.ServiceID,
		m.EscalationPolicyID,
		m.TeamID,
		m.ServiceType,
		m.ScopeID,
	)
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeIncidentFleetCursor(m FleetIncidentMatch, k FleetIncidentKeyset) (string, error) {
	if k.IncidentID == "" || k.Provider == "" || k.ScopeID == "" {
		return "", fmt.Errorf("incomplete incident keyset: incident_id, provider, and scope_id are required")
	}
	payload := incidentFleetCursor{
		Version:      fleetCursorVersion,
		Kind:         fleetCursorKindIncidents,
		FilterDigest: incidentFilterDigest(m),
		IncidentID:   k.IncidentID,
		Provider:     k.Provider,
		ScopeID:      k.ScopeID,
	}
	if k.CreatedAt != nil {
		payload.HasCreatedAt = true
		payload.CreatedAt = k.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return encodeCursorJSON(payload)
}

func decodeIncidentFleetCursor(token string, m FleetIncidentMatch) (*FleetIncidentKeyset, error) {
	var c incidentFleetCursor
	if err := decodeCursorJSON(token, &c); err != nil {
		return nil, err
	}
	if c.Version != fleetCursorVersion || c.Kind != fleetCursorKindIncidents ||
		c.IncidentID == "" || c.Provider == "" || c.ScopeID == "" ||
		c.FilterDigest != incidentFilterDigest(m) {
		return nil, errBadFleetCursor
	}
	var createdAt *time.Time
	if c.HasCreatedAt {
		if c.CreatedAt == "" {
			return nil, errBadFleetCursor
		}
		parsed, err := time.Parse(time.RFC3339Nano, c.CreatedAt)
		if err != nil {
			return nil, errBadFleetCursor
		}
		utc := parsed.UTC()
		createdAt = &utc
	} else if c.CreatedAt != "" {
		return nil, errBadFleetCursor
	}
	return &FleetIncidentKeyset{
		CreatedAt:  createdAt,
		IncidentID: c.IncidentID,
		Provider:   c.Provider,
		ScopeID:    c.ScopeID,
	}, nil
}

func encodeEntityFleetCursor(m FleetEntityMatch, k FleetEntityKeyset) (string, error) {
	if k.EntityKind == "" || k.EntityID == "" || k.ScopeID == "" {
		return "", fmt.Errorf("incomplete entity keyset: entity_kind, entity_id, and scope_id are required")
	}
	return encodeCursorJSON(entityFleetCursor{
		Version:      fleetCursorVersion,
		Kind:         fleetCursorKindEntities,
		FilterDigest: entityFilterDigest(m),
		EntityKind:   k.EntityKind,
		Name:         k.Name,
		EntityID:     k.EntityID,
		ScopeID:      k.ScopeID,
	})
}

func decodeEntityFleetCursor(token string, m FleetEntityMatch) (*FleetEntityKeyset, error) {
	var c entityFleetCursor
	if err := decodeCursorJSON(token, &c); err != nil {
		return nil, err
	}
	if c.Version != fleetCursorVersion || c.Kind != fleetCursorKindEntities ||
		c.EntityKind == "" || c.EntityID == "" || c.ScopeID == "" ||
		c.FilterDigest != entityFilterDigest(m) {
		return nil, errBadFleetCursor
	}
	return &FleetEntityKeyset{
		EntityKind: c.EntityKind,
		Name:       c.Name,
		EntityID:   c.EntityID,
		ScopeID:    c.ScopeID,
	}, nil
}

func encodeCursorJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > fleetCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), fleetCursorMaxLength)
	}
	return token, nil
}

func decodeCursorJSON(token string, dst any) error {
	if token == "" || len(token) > fleetCursorMaxLength {
		return errBadFleetCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return errBadFleetCursor
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errBadFleetCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errBadFleetCursor
	}
	return nil
}
