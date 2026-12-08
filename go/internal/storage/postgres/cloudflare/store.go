// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultMaxOriginCandidateRows caps how many rows each targeted origin or
// security/listener query loads before failing closed with Truncated=true.
const DefaultMaxOriginCandidateRows = 50000

var awsOriginEndpointResourceTypes = []string{
	"aws_elbv2_load_balancer",
	"aws_elb_load_balancer",
	"aws_cloudfront_distribution",
}

var gcpOriginAssetTypes = []string{
	"compute.googleapis.com/ForwardingRule",
	"compute.googleapis.com/GlobalForwardingRule",
}

// OriginCandidateFact represents one active-generation AWS or GCP origin,
// listener/rule, or security-group rule fact row loaded for Cloudflare origin
// correlation and origin-bypass evaluation.
type OriginCandidateFact struct {
	FactID       string
	ScopeID      string
	GenerationID string
	FactKind     string
	Payload      json.RawMessage
	ObservedAt   time.Time
}

// OriginCandidateSet holds bounded active-generation origin candidate and
// attached security/listener facts plus truncation indicators distinguishing
// Step 1 origin-candidate overflow from Step 2 security-evidence overflow.
type OriginCandidateSet struct {
	Facts                     []OriginCandidateFact
	Truncated                 bool
	CandidatesTruncated       bool
	SecurityEvidenceTruncated bool
}

// OriginCandidateStore reads active-generation AWS and GCP origin candidate
// facts from Postgres whose canonical CloudResource nodes are committed.
type OriginCandidateStore struct {
	DB      db.Queryer
	MaxRows int
}

// NewOriginCandidateStore returns an OriginCandidateStore backed by queryer.
func NewOriginCandidateStore(queryer db.Queryer) *OriginCandidateStore {
	return &OriginCandidateStore{
		DB:      queryer,
		MaxRows: DefaultMaxOriginCandidateRows,
	}
}

// LoadOriginCandidates loads active-generation AWS (ALB/ELB/CloudFront) and
// GCP forwarding-rule origins whose canonical nodes are committed in
// graph_projection_phase_state, followed by targeted listeners, ingress-only
// security-group rules, and ALB rules attached to those matched load balancers.
// When any query overflows MaxRows (probed via LIMIT+1), Truncated is true so
// callers fail closed on bypass posture assertions instead of emitting a false
// safe state.
func (s *OriginCandidateStore) LoadOriginCandidates(ctx context.Context) (OriginCandidateSet, error) {
	if s == nil || s.DB == nil {
		return OriginCandidateSet{}, fmt.Errorf("cloudflare: origin candidate database is required")
	}
	limit := s.MaxRows
	if limit <= 0 {
		limit = DefaultMaxOriginCandidateRows
	}

	endpoints, step1Truncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_candidates"),
		"load active cloudflare origin endpoints",
		loadOriginEndpointCandidatesSQL,
		limit,
		array.StringArray(awsOriginEndpointResourceTypes),
		array.StringArray(gcpOriginAssetTypes),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	out := OriginCandidateSet{
		Facts:               endpoints,
		Truncated:           step1Truncated,
		CandidatesTruncated: step1Truncated,
	}

	albIDs, sgIDs := extractMatchedLBKeysAndSGs(endpoints)
	if len(albIDs) == 0 && len(sgIDs) == 0 {
		return out, nil
	}

	attached, step2aTruncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_listeners_and_sgs"),
		"load matched cloudflare origin listeners and ingress security rules",
		loadMatchedOriginListenersAndSGSQL,
		limit,
		array.StringArray(albIDs),
		array.StringArray(sgIDs),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if step2aTruncated {
		out.SecurityEvidenceTruncated = true
		out.Truncated = true
	}
	out.Facts = append(out.Facts, attached...)

	listenerIDs := extractMatchedListenerARNs(attached)
	if len(listenerIDs) == 0 {
		return out, nil
	}

	rules, step2bTruncated, err := s.queryCandidateFacts(
		db.WithQuerySummary(ctx, "cloudflare.load_origin_listener_rules"),
		"load matched cloudflare ALB listener rules",
		loadMatchedALBListenerRulesSQL,
		limit,
		array.StringArray(listenerIDs),
		limit+1,
	)
	if err != nil {
		return OriginCandidateSet{}, err
	}
	if step2bTruncated {
		out.SecurityEvidenceTruncated = true
		out.Truncated = true
	}
	out.Facts = append(out.Facts, rules...)
	return out, nil
}

func (s *OriginCandidateStore) queryCandidateFacts(
	ctx context.Context,
	opDesc string,
	query string,
	limit int,
	args ...any,
) ([]OriginCandidateFact, bool, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", opDesc, err)
	}
	defer func() { _ = rows.Close() }()

	var out []OriginCandidateFact
	for rows.Next() {
		var row OriginCandidateFact
		var payload []byte
		if err := rows.Scan(
			&row.FactID,
			&row.ScopeID,
			&row.GenerationID,
			&row.FactKind,
			&payload,
			&row.ObservedAt,
		); err != nil {
			return nil, false, fmt.Errorf("scan cloudflare origin candidate row: %w", err)
		}
		row.Payload = payload
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate cloudflare origin candidate rows: %w", err)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

type awsLBAttributes struct {
	SecurityGroups   []string         `json:"security_groups"`
	SecurityGroupIDs []string         `json:"security_group_ids"`
	Nested           *awsLBAttributes `json:"attributes"`
}

type awsResourceKeyPayload struct {
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id"`
	ARN          string          `json:"arn"`
	Attributes   awsLBAttributes `json:"attributes"`
}

func extractMatchedLBKeysAndSGs(facts []OriginCandidateFact) (albIDs, sgIDs []string) {
	albIDs = make([]string, 0)
	sgIDs = make([]string, 0)
	albSeen := make(map[string]struct{})
	sgSeen := make(map[string]struct{})

	for _, f := range facts {
		if f.FactKind != "aws_resource" {
			continue
		}
		var doc awsResourceKeyPayload
		if err := json.Unmarshal(f.Payload, &doc); err != nil {
			continue
		}
		switch doc.ResourceType {
		case "aws_elbv2_load_balancer":
			addCleanUnique(&albIDs, albSeen, doc.ARN, doc.ResourceID)
			collectAttrSGs(&sgIDs, sgSeen, &doc.Attributes)
		case "aws_elb_load_balancer":
			collectAttrSGs(&sgIDs, sgSeen, &doc.Attributes)
		}
	}
	slices.Sort(albIDs)
	slices.Sort(sgIDs)
	return albIDs, sgIDs
}

func collectAttrSGs(dst *[]string, seen map[string]struct{}, attrs *awsLBAttributes) {
	if attrs == nil {
		return
	}
	addCleanUnique(dst, seen, attrs.SecurityGroups...)
	addCleanUnique(dst, seen, attrs.SecurityGroupIDs...)
	if attrs.Nested != nil {
		addCleanUnique(dst, seen, attrs.Nested.SecurityGroups...)
		addCleanUnique(dst, seen, attrs.Nested.SecurityGroupIDs...)
	}
}

func extractMatchedListenerARNs(facts []OriginCandidateFact) []string {
	listenerIDs := make([]string, 0)
	seen := make(map[string]struct{})
	for _, f := range facts {
		if f.FactKind != "aws_resource" {
			continue
		}
		var doc awsResourceKeyPayload
		if err := json.Unmarshal(f.Payload, &doc); err != nil || doc.ResourceType != "aws_elbv2_listener" {
			continue
		}
		addCleanUnique(&listenerIDs, seen, doc.ARN, doc.ResourceID)
	}
	slices.Sort(listenerIDs)
	return listenerIDs
}

func addCleanUnique(dst *[]string, seen map[string]struct{}, values ...string) {
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		*dst = append(*dst, trimmed)
	}
}

const awsCanonicalNodesCommittedPhasePredicate = `EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'aws_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )`

const gcpCanonicalNodesCommittedPhasePredicate = `EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'gcp_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )`

const loadOriginEndpointCandidatesSQL = `
SELECT fact_id, scope_id, generation_id, fact_kind, payload, observed_at
FROM (
    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = ANY($1::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'gcp_cloud_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'gcp'
      AND COALESCE(fr.payload->>'asset_type', '') = ANY($2::text[])
      AND ` + gcpCanonicalNodesCommittedPhasePredicate + `
) AS active_endpoints
ORDER BY observed_at ASC, fact_id ASC
LIMIT $3`

const loadMatchedOriginListenersAndSGSQL = `
SELECT fact_id, scope_id, generation_id, fact_kind, payload, observed_at
FROM (
    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = 'aws_elbv2_listener'
      AND COALESCE(
          NULLIF(fr.payload->'attributes'->>'load_balancer_arn', ''),
          NULLIF(fr.payload->'attributes'->'attributes'->>'load_balancer_arn', ''),
          NULLIF(fr.payload->>'load_balancer_arn', ''),
          ''
      ) = ANY($1::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_security_group_rule'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND LOWER(COALESCE(fr.payload->>'direction', '')) = 'ingress'
      AND COALESCE(fr.payload->>'group_id', '') = ANY($2::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `

    UNION ALL

    SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    INNER JOIN fact_records fr
        ON fr.scope_id = s.scope_id
       AND fr.generation_id = s.active_generation_id
       AND fr.fact_kind = 'aws_resource'
       AND fr.is_tombstone = FALSE
    WHERE s.status = 'active'
      AND s.source_system = 'aws'
      AND COALESCE(fr.payload->>'resource_type', '') = 'aws_ec2_security_group_rule'
      AND LOWER(COALESCE(fr.payload->'attributes'->>'is_egress', '')) <> 'true'
      AND LOWER(COALESCE(fr.payload->'attributes'->'attributes'->>'is_egress', '')) <> 'true'
      AND COALESCE(
          NULLIF(fr.payload->'attributes'->>'group_id', ''),
          NULLIF(fr.payload->'attributes'->'attributes'->>'group_id', ''),
          ''
      ) = ANY($2::text[])
      AND ` + awsCanonicalNodesCommittedPhasePredicate + `
) AS attached_origin_rules
ORDER BY observed_at ASC, fact_id ASC
LIMIT $3`

const loadMatchedALBListenerRulesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'aws_resource'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'aws'
  AND COALESCE(fr.payload->>'resource_type', '') = 'aws_elbv2_rule'
  AND COALESCE(
      NULLIF(fr.payload->'attributes'->>'listener_arn', ''),
      NULLIF(fr.payload->'attributes'->'attributes'->>'listener_arn', ''),
      NULLIF(fr.payload->>'listener_arn', ''),
      ''
  ) = ANY($1::text[])
  AND ` + awsCanonicalNodesCommittedPhasePredicate + `
ORDER BY fr.observed_at ASC, fr.fact_id ASC
LIMIT $2`
