// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultLimit is the default page size for DNS record reads.
	DefaultLimit = 50
	// MaxLimit is the maximum page size permitted for DNS record reads.
	MaxLimit = 200
)

var (
	// ErrInvalidFilter reports an unsupported provider or filter value.
	ErrInvalidFilter = errors.New("clouddns: invalid filter")
	// ErrInvalidCursor reports a malformed or undecodable keyset cursor.
	ErrInvalidCursor = errors.New("clouddns: invalid cursor")
)

// Record represents one materialized DNS record row in dns_records_current.
type Record struct {
	RecordUID               string    `json:"record_uid"`
	Provider                string    `json:"provider"`
	ScopeID                 string    `json:"scope_id"`
	GenerationID            string    `json:"generation_id"`
	AccountID               string    `json:"account_id"`
	Region                  string    `json:"region"`
	HostedZoneID            string    `json:"hosted_zone_id"`
	HostedZoneName          string    `json:"hosted_zone_name"`
	RecordName              string    `json:"record_name"`
	NormalizedRecordName    string    `json:"normalized_record_name"`
	RecordType              string    `json:"record_type"`
	TTL                     *int64    `json:"ttl,omitempty"`
	Targets                 []string  `json:"targets"`
	AliasTargetDNSName      string    `json:"alias_target_dns_name,omitempty"`
	AliasTargetHostedZoneID string    `json:"alias_target_hosted_zone_id,omitempty"`
	TargetCloudResourceUID  string    `json:"target_cloud_resource_uid,omitempty"`
	ZoneCloudResourceUID    string    `json:"zone_cloud_resource_uid,omitempty"`
	IsFingerprinted         bool      `json:"is_fingerprinted"`
	OwningRepoID            string    `json:"owning_repo_id,omitempty"`
	UpdatedAt               time.Time `json:"updated_at"`
}

// AccountResourceFact carries one active cloud resource fact payload loaded
// for cross-scope zone or target join resolution within the same provider account.
type AccountResourceFact struct {
	FactID       string
	ScopeID      string
	GenerationID string
	FactKind     string
	Payload      []byte
	ObservedAt   time.Time
}

// AccountSiblingScope reports one sibling resource ingestion scope in the
// same provider account and whether its active generation has committed
// canonical CloudResource nodes in graph_projection_phase_state.
type AccountSiblingScope struct {
	ScopeID            string
	ActiveGenerationID string
	GenerationActive   bool
	NodesCommitted     bool
	GenerationPending  bool
}

// Filter scopes and pages a ReadDNSRecords query.
type Filter struct {
	Provider        string
	AccountID       string
	HostedZoneID    string
	HostedZoneName  string
	RecordName      string
	RecordType      string
	Target          string
	OwningRepoID    string
	Limit           int
	Cursor          string
	AllScopes       bool
	AllowedScopeIDs []string
	AllowedRepoIDs  []string
}

// Page is one deterministic keyset-paged result slice from dns_records_current.
type Page struct {
	Records    []Record
	Count      int
	Limit      int
	Truncated  bool
	NextCursor string
}

// Cursor encodes the deterministic keyset sort tuple for dns_records_current.
type Cursor struct {
	NormalizedRecordName string `json:"n"`
	RecordType           string `json:"t"`
	HostedZoneID         string `json:"z"`
	RecordUID            string `json:"u"`
}

// Encode serializes the keyset cursor into an opaque URL-safe string.
func (c Cursor) Encode() (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode dns cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeCursor validates and decodes an opaque keyset cursor.
func DecodeCursor(raw string) (Cursor, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Cursor{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return Cursor{}, fmt.Errorf("%w: malformed base64 cursor", ErrInvalidCursor)
	}
	var cursor Cursor
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		return Cursor{}, fmt.Errorf("%w: malformed cursor payload", ErrInvalidCursor)
	}
	if strings.TrimSpace(cursor.RecordUID) == "" {
		return Cursor{}, fmt.Errorf("%w: cursor missing record uid", ErrInvalidCursor)
	}
	return cursor, nil
}

// IsValidProvider reports whether provider is one of aws, gcp, azure, or cloudflare.
func IsValidProvider(provider string) bool {
	switch provider {
	case "aws", "gcp", "azure", "cloudflare":
		return true
	default:
		return false
	}
}

// NormalizeDNSName lowercases and trims surrounding whitespace and any trailing dot.
func NormalizeDNSName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// NormalizeUnfingerprintedTargets canonicalizes non-empty target values for
// un-fingerprinted DNS records, normalizing hostname/address targets (A, AAAA,
// CNAME, ALIAS, NS, PTR) via NormalizeDNSName while preserving case-sensitive
// payloads such as TXT records.
func NormalizeUnfingerprintedTargets(recordType string, targets []string) []string {
	if len(targets) == 0 {
		return []string{}
	}
	normalizeHost := false
	switch strings.ToUpper(strings.TrimSpace(recordType)) {
	case "A", "AAAA", "CNAME", "ALIAS", "NS", "PTR":
		normalizeHost = true
	}
	seen := make(map[string]struct{}, len(targets))
	out := make([]string, 0, len(targets))
	for _, raw := range targets {
		val := strings.TrimSpace(raw)
		if normalizeHost {
			val = NormalizeDNSName(val)
		}
		if val == "" {
			continue
		}
		if _, dup := seen[val]; dup {
			continue
		}
		seen[val] = struct{}{}
		out = append(out, val)
	}
	return out
}
