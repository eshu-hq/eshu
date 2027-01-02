// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// Lifecycle status and source values persisted in rule_pack_registry.
const (
	StatusActive  = "active"
	StatusRetired = "retired"

	SourceEmbedded = "embedded"
	SourceExternal = "external"
)

// GrantedEdge describes one edge output granted to a rule pack for retraction.
type GrantedEdge struct {
	EdgeType    string `json:"edge_type"`
	SourceLabel string `json:"source_label"`
	TargetLabel string `json:"target_label"`
}

// GrantedNodeProperty describes one node_properties output granted to a rule
// pack for retraction.
type GrantedNodeProperty struct {
	Label       string   `json:"label"`
	IdentityKey string   `json:"identity_key"`
	Properties  []string `json:"properties"`
}

// GrantedNode describes one node output granted to a rule pack for retraction.
type GrantedNode struct {
	Label        string   `json:"label"`
	IdentityKeys []string `json:"identity_keys"`
}

// GrantedOutputs records the exact retract descriptor persisted in
// rule_pack_registry.granted_outputs so a pack whose YAML is deleted before
// restart can still be retracted cleanly in strict edge -> node_properties ->
// node order.
type GrantedOutputs struct {
	Edges            []GrantedEdge         `json:"edges"`
	NodeProperties   []GrantedNodeProperty `json:"node_properties"`
	Nodes            []GrantedNode         `json:"nodes"`
	RetractNodes     bool                  `json:"retract_nodes"`
	AdoptLegacyOwner bool                  `json:"adopt_legacy_owner"`
}

// Normalized returns a canonically ordered copy of g with non-nil slices so
// JSON persistence and equality checks are deterministic.
func (g GrantedOutputs) Normalized() GrantedOutputs {
	edges := make([]GrantedEdge, len(g.Edges))
	copy(edges, g.Edges)
	slices.SortFunc(edges, func(a, b GrantedEdge) int {
		return cmp.Or(
			cmp.Compare(a.EdgeType, b.EdgeType),
			cmp.Compare(a.SourceLabel, b.SourceLabel),
			cmp.Compare(a.TargetLabel, b.TargetLabel),
		)
	})

	nodeProps := make([]GrantedNodeProperty, len(g.NodeProperties))
	for i, np := range g.NodeProperties {
		props := slices.Clone(np.Properties)
		if props == nil {
			props = []string{}
		}
		slices.Sort(props)
		nodeProps[i] = GrantedNodeProperty{
			Label:       np.Label,
			IdentityKey: np.IdentityKey,
			Properties:  props,
		}
	}
	slices.SortFunc(nodeProps, func(a, b GrantedNodeProperty) int {
		return cmp.Or(
			cmp.Compare(a.Label, b.Label),
			cmp.Compare(a.IdentityKey, b.IdentityKey),
		)
	})

	nodes := make([]GrantedNode, len(g.Nodes))
	for i, n := range g.Nodes {
		keys := slices.Clone(n.IdentityKeys)
		if keys == nil {
			keys = []string{}
		}
		nodes[i] = GrantedNode{
			Label:        n.Label,
			IdentityKeys: keys,
		}
	}
	slices.SortFunc(nodes, func(a, b GrantedNode) int {
		return cmp.Compare(a.Label, b.Label)
	})

	return GrantedOutputs{
		Edges:            edges,
		NodeProperties:   nodeProps,
		Nodes:            nodes,
		RetractNodes:     g.RetractNodes,
		AdoptLegacyOwner: g.AdoptLegacyOwner,
	}
}

// Equal reports whether g and other represent the same canonical retract
// descriptor.
func (g GrantedOutputs) Equal(other GrantedOutputs) bool {
	a := g.Normalized()
	b := other.Normalized()
	if a.RetractNodes != b.RetractNodes || a.AdoptLegacyOwner != b.AdoptLegacyOwner {
		return false
	}
	if !slices.Equal(a.Edges, b.Edges) {
		return false
	}
	if len(a.NodeProperties) != len(b.NodeProperties) {
		return false
	}
	for i := range a.NodeProperties {
		if a.NodeProperties[i].Label != b.NodeProperties[i].Label ||
			a.NodeProperties[i].IdentityKey != b.NodeProperties[i].IdentityKey ||
			!slices.Equal(a.NodeProperties[i].Properties, b.NodeProperties[i].Properties) {
			return false
		}
	}
	if len(a.Nodes) != len(b.Nodes) {
		return false
	}
	for i := range a.Nodes {
		if a.Nodes[i].Label != b.Nodes[i].Label ||
			!slices.Equal(a.Nodes[i].IdentityKeys, b.Nodes[i].IdentityKeys) {
			return false
		}
	}
	return true
}

// PackInputMetadata describes one declared fact input persisted in
// rule_pack_registry.pack_metadata for read-only API detail responses.
type PackInputMetadata struct {
	Name          string `json:"name"`
	FactKind      string `json:"fact_kind"`
	SchemaVersion string `json:"schema_version,omitempty"`
	Scope         string `json:"scope,omitempty"`
}

// PackRuleMetadata describes one declared rule step persisted in
// rule_pack_registry.pack_metadata for read-only API detail responses.
type PackRuleMetadata struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// PackMetadata records bounded rule-pack descriptive metadata persisted in
// rule_pack_registry.pack_metadata so read-only API detail responses can serve
// description, readiness_phase, inputs, and rules without reading pack YAML.
type PackMetadata struct {
	Description    string              `json:"description,omitempty"`
	ReadinessPhase string              `json:"readiness_phase,omitempty"`
	Inputs         []PackInputMetadata `json:"inputs"`
	Rules          []PackRuleMetadata  `json:"rules"`
}

// Normalized returns a copy of m with non-nil slices and trimmed scalar fields.
func (m PackMetadata) Normalized() PackMetadata {
	inputs := make([]PackInputMetadata, len(m.Inputs))
	copy(inputs, m.Inputs)
	rules := make([]PackRuleMetadata, len(m.Rules))
	copy(rules, m.Rules)
	return PackMetadata{
		Description:    strings.TrimSpace(m.Description),
		ReadinessPhase: strings.TrimSpace(m.ReadinessPhase),
		Inputs:         inputs,
		Rules:          rules,
	}
}

// Equal reports whether m and other contain identical normalized pack metadata.
func (m PackMetadata) Equal(other PackMetadata) bool {
	a := m.Normalized()
	b := other.Normalized()
	return a.Description == b.Description &&
		a.ReadinessPhase == b.ReadinessPhase &&
		slices.Equal(a.Inputs, b.Inputs) &&
		slices.Equal(a.Rules, b.Rules)
}

// Record represents one row in rule_pack_registry.
type Record struct {
	Name             string
	Domain           string
	Source           string
	Version          string
	PackDigest       string
	EvidenceSource   string
	WorkerLane       string
	ProvenancePrefix string
	GrantedOutputs   GrantedOutputs
	PackMetadata     PackMetadata
	Status           string
	RegisteredAt     time.Time
	UpdatedAt        time.Time
	RetiredAt        *time.Time
}

// ActiveScope pairs an active scope_id with its non-null active_generation_id.
type ActiveScope struct {
	ScopeID            string
	ActiveGenerationID string
}

// Store persists rule_pack_registry rows and reads active scopes over a
// db.ExecQueryer.
type Store struct {
	database db.ExecQueryer
}

// NewStore constructs a rule_pack_registry store backed by database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{database: database}
}

const listRecordsSQL = `
SELECT name, domain, source, version, pack_digest, evidence_source,
       worker_lane, provenance_prefix, granted_outputs, pack_metadata,
       status, registered_at, updated_at, retired_at
FROM rule_pack_registry
ORDER BY name ASC
`

const getRecordSQL = `
SELECT name, domain, source, version, pack_digest, evidence_source,
       worker_lane, provenance_prefix, granted_outputs, pack_metadata,
       status, registered_at, updated_at, retired_at
FROM rule_pack_registry
WHERE name = $1
`

const upsertActiveRecordSQL = `
INSERT INTO rule_pack_registry (
    name, domain, source, version, pack_digest, evidence_source,
    worker_lane, provenance_prefix, granted_outputs, pack_metadata,
    status, registered_at, updated_at, retired_at
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9::jsonb, $10::jsonb,
    'active', $11, $12, NULL
)
ON CONFLICT (name) DO UPDATE SET
    domain            = EXCLUDED.domain,
    source            = EXCLUDED.source,
    version           = EXCLUDED.version,
    pack_digest       = EXCLUDED.pack_digest,
    evidence_source   = EXCLUDED.evidence_source,
    worker_lane       = EXCLUDED.worker_lane,
    provenance_prefix = EXCLUDED.provenance_prefix,
    granted_outputs   = EXCLUDED.granted_outputs,
    pack_metadata     = EXCLUDED.pack_metadata,
    status            = 'active',
    updated_at        = EXCLUDED.updated_at,
    retired_at        = NULL
`

const markRetiredSQL = `
UPDATE rule_pack_registry
SET status     = 'retired',
    updated_at = $2,
    retired_at = $2
WHERE name = $1
`

const listActiveScopesSQL = `
SELECT scope_id, active_generation_id
FROM ingestion_scopes
WHERE active_generation_id IS NOT NULL
ORDER BY scope_id ASC
`

const listActiveScopesForFactKindsSQL = `
SELECT s.scope_id, s.active_generation_id
FROM ingestion_scopes AS s
WHERE s.active_generation_id IS NOT NULL
  AND EXISTS (
      SELECT 1
      FROM public.fact_records AS f
      WHERE f.domain_family IN (` + pgshared.AllDomainFamiliesPredicateLiteral + `)
        AND f.scope_id = s.scope_id
        AND f.generation_id = s.active_generation_id
        AND f.is_tombstone = FALSE
        AND f.fact_kind = ANY($1::text[])
  )
ORDER BY s.scope_id ASC
`

// List returns all rows from rule_pack_registry ordered by name ascending.
func (s *Store) List(ctx context.Context) ([]Record, error) {
	if s == nil || s.database == nil {
		return nil, errors.New("rule_pack_registry store database is required")
	}
	rows, err := s.database.QueryContext(ctx, listRecordsSQL)
	if err != nil {
		return nil, fmt.Errorf("list rule_pack_registry: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]Record, 0)
	for rows.Next() {
		rec, scanErr := scanRecord(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rule_pack_registry: %w", err)
	}
	return records, nil
}

// Get returns the rule_pack_registry row for name, or (zero, false, nil) if no
// row exists.
func (s *Store) Get(ctx context.Context, name string) (Record, bool, error) {
	if s == nil || s.database == nil {
		return Record{}, false, errors.New("rule_pack_registry store database is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Record{}, false, errors.New("rule_pack_registry get requires non-empty name")
	}
	rows, err := s.database.QueryContext(ctx, getRecordSQL, name)
	if err != nil {
		return Record{}, false, fmt.Errorf("get rule_pack_registry %q: %w", name, err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Record{}, false, fmt.Errorf("get rule_pack_registry %q: %w", name, err)
		}
		return Record{}, false, nil
	}
	rec, err := scanRecord(rows)
	if err != nil {
		return Record{}, false, err
	}
	return rec, true, nil
}

// UpsertActive inserts or updates a rule_pack_registry row as active, clearing
// retired_at and preserving registered_at on updates.
func (s *Store) UpsertActive(ctx context.Context, rec Record) error {
	if s == nil || s.database == nil {
		return errors.New("rule_pack_registry store database is required")
	}
	if err := validateActiveRecord(rec); err != nil {
		return err
	}

	grantedJSON, err := marshalRegistryJSON(rec.GrantedOutputs.Normalized(), "granted_outputs", rec.Name)
	if err != nil {
		return err
	}
	metaJSON, err := marshalRegistryJSON(rec.PackMetadata.Normalized(), "pack_metadata", rec.Name)
	if err != nil {
		return err
	}

	updatedAt := rec.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	registeredAt := rec.RegisteredAt.UTC()
	if registeredAt.IsZero() {
		registeredAt = updatedAt
	}

	if _, err := s.database.ExecContext(
		ctx,
		upsertActiveRecordSQL,
		strings.TrimSpace(rec.Name),
		strings.TrimSpace(rec.Domain),
		strings.TrimSpace(rec.Source),
		strings.TrimSpace(rec.Version),
		strings.TrimSpace(rec.PackDigest),
		strings.TrimSpace(rec.EvidenceSource),
		strings.TrimSpace(rec.WorkerLane),
		strings.TrimSpace(rec.ProvenancePrefix),
		grantedJSON,
		metaJSON,
		registeredAt,
		updatedAt,
	); err != nil {
		return fmt.Errorf("upsert active rule pack %q: %w", rec.Name, err)
	}
	return nil
}

// MarkRetired transitions name to status='retired' and sets retired_at and
// updated_at to retiredAt.
func (s *Store) MarkRetired(ctx context.Context, name string, retiredAt time.Time) error {
	if s == nil || s.database == nil {
		return errors.New("rule_pack_registry store database is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("rule_pack_registry mark retired requires non-empty name")
	}
	at := retiredAt.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if _, err := s.database.ExecContext(ctx, markRetiredSQL, name, at); err != nil {
		return fmt.Errorf("mark rule pack %q retired: %w", name, err)
	}
	return nil
}

// ListActiveScopes returns every ingestion scope with a non-null
// active_generation_id, ordered by scope_id ascending.
func (s *Store) ListActiveScopes(ctx context.Context) ([]ActiveScope, error) {
	if s == nil || s.database == nil {
		return nil, errors.New("rule_pack_registry store database is required")
	}
	rows, err := s.database.QueryContext(ctx, listActiveScopesSQL)
	if err != nil {
		return nil, fmt.Errorf("list active scopes for rule pack reconcile: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanActiveScopes(rows)
}

// ListActiveScopesForFactKinds returns every ingestion scope with a non-null
// active_generation_id that has at least one non-tombstone fact matching any of
// factKinds in its active generation, ordered by scope_id ascending.
func (s *Store) ListActiveScopesForFactKinds(ctx context.Context, factKinds []string) ([]ActiveScope, error) {
	if s == nil || s.database == nil {
		return nil, errors.New("rule_pack_registry store database is required")
	}
	kinds := normalizeFactKinds(factKinds)
	if len(kinds) == 0 {
		return nil, nil
	}
	query := pgshared.NarrowDomainFamilyPredicate(
		listActiveScopesForFactKindsSQL,
		pgshared.DomainFamiliesForFactKinds(kinds),
	)
	rows, err := s.database.QueryContext(ctx, query, array.StringArray(kinds))
	if err != nil {
		return nil, fmt.Errorf("list active scopes for rule pack fact kinds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanActiveScopes(rows)
}

func scanActiveScopes(rows db.Rows) ([]ActiveScope, error) {
	scopes := make([]ActiveScope, 0)
	for rows.Next() {
		var scopeID, genID string
		if err := rows.Scan(&scopeID, &genID); err != nil {
			return nil, fmt.Errorf("scan active scope for rule pack reconcile: %w", err)
		}
		scopeID = strings.TrimSpace(scopeID)
		genID = strings.TrimSpace(genID)
		if scopeID == "" || genID == "" {
			continue
		}
		scopes = append(scopes, ActiveScope{
			ScopeID:            scopeID,
			ActiveGenerationID: genID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active scopes for rule pack reconcile: %w", err)
	}
	return scopes, nil
}

func normalizeFactKinds(factKinds []string) []string {
	seen := make(map[string]struct{}, len(factKinds))
	out := make([]string, 0, len(factKinds))
	for _, kind := range factKinds {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		if _, dup := seen[kind]; dup {
			continue
		}
		seen[kind] = struct{}{}
		out = append(out, kind)
	}
	slices.Sort(out)
	return out
}

func marshalRegistryJSON(value any, field, packName string) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("marshal %s for rule pack %q: %w", field, packName, err)
	}
	return string(raw), nil
}

func isValidSource(source string) bool {
	switch source {
	case SourceEmbedded, SourceExternal:
		return true
	default:
		return false
	}
}

func validateActiveRecord(rec Record) error {
	switch {
	case strings.TrimSpace(rec.Name) == "":
		return errors.New("rule_pack_registry record requires non-empty name")
	case strings.TrimSpace(rec.Domain) == "":
		return fmt.Errorf("rule_pack_registry record %q requires non-empty domain", rec.Name)
	case !isValidSource(rec.Source):
		return fmt.Errorf("rule_pack_registry record %q has invalid source %q", rec.Name, rec.Source)
	case strings.TrimSpace(rec.Version) == "":
		return fmt.Errorf("rule_pack_registry record %q requires non-empty version", rec.Name)
	case strings.TrimSpace(rec.PackDigest) == "":
		return fmt.Errorf("rule_pack_registry record %q requires non-empty pack_digest", rec.Name)
	case strings.TrimSpace(rec.EvidenceSource) == "":
		return fmt.Errorf("rule_pack_registry record %q requires non-empty evidence_source", rec.Name)
	case strings.TrimSpace(rec.WorkerLane) == "":
		return fmt.Errorf("rule_pack_registry record %q requires non-empty worker_lane", rec.Name)
	default:
		return nil
	}
}

func scanRecord(rows db.Rows) (Record, error) {
	var (
		rec          Record
		grantedRaw   []byte
		metaRaw      []byte
		registeredAt sql.NullTime
		updatedAt    sql.NullTime
		retiredAt    sql.NullTime
	)
	if err := rows.Scan(
		&rec.Name,
		&rec.Domain,
		&rec.Source,
		&rec.Version,
		&rec.PackDigest,
		&rec.EvidenceSource,
		&rec.WorkerLane,
		&rec.ProvenancePrefix,
		&grantedRaw,
		&metaRaw,
		&rec.Status,
		&registeredAt,
		&updatedAt,
		&retiredAt,
	); err != nil {
		return Record{}, fmt.Errorf("scan rule_pack_registry row: %w", err)
	}
	if len(strings.TrimSpace(string(grantedRaw))) > 0 {
		if err := json.Unmarshal(grantedRaw, &rec.GrantedOutputs); err != nil {
			return Record{}, fmt.Errorf("unmarshal granted_outputs for rule pack %q: %w", rec.Name, err)
		}
	}
	rec.GrantedOutputs = rec.GrantedOutputs.Normalized()

	if len(strings.TrimSpace(string(metaRaw))) > 0 {
		if err := json.Unmarshal(metaRaw, &rec.PackMetadata); err != nil {
			return Record{}, fmt.Errorf("unmarshal pack_metadata for rule pack %q: %w", rec.Name, err)
		}
	}
	rec.PackMetadata = rec.PackMetadata.Normalized()

	if registeredAt.Valid {
		rec.RegisteredAt = registeredAt.Time.UTC()
	}
	if updatedAt.Valid {
		rec.UpdatedAt = updatedAt.Time.UTC()
	}
	if retiredAt.Valid {
		t := retiredAt.Time.UTC()
		rec.RetiredAt = &t
	}
	return rec, nil
}
