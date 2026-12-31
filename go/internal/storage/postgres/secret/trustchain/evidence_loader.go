// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	secretsiamcontract "github.com/eshu-hq/eshu/go/internal/contract/secrets/iam"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// SeedFactLister loads one scope generation's source facts filtered by fact
// kind. Root storage/postgres.FactStore satisfies it directly.
type SeedFactLister interface {
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
}

// EvidenceLoader loads the redaction-safe source packet for the secrets/IAM
// trust-chain reducer by reading the triggering generation via SeedLister and
// expanding across active generations via explicit join anchors.
type EvidenceLoader struct {
	database   db.Queryer
	seedLister SeedFactLister
}

// NewEvidenceLoader binds the secrets/IAM trust-chain evidence loader.
func NewEvidenceLoader(database db.Queryer, seedLister SeedFactLister) EvidenceLoader {
	return EvidenceLoader{database: database, seedLister: seedLister}
}

const secretsIAMTrustChainMaxExpansionPasses = 4

// secretsIAMTrustChainExpansionFactKinds is the subset of
// identity.SecretsIAMFactKinds the trust-chain build or the anchor extractor
// actually consumes, derived as the sorted union of the two consumers'
// own lists (#12614): secretsiam.SecretsIAMTrustChainBuildFactKinds beside
// the build switch, and secretsIAMTrustChainAnchorOnlyFactKinds beside the
// anchor extractor. The remaining kinds (RBAC role/binding, Vault mount,
// identity entity/alias, secret-engine mount, IAM instance profile and
// access-analyzer findings) are decoded by neither, so widening the
// cross-scope scan or its partial index to them would only add heap reads.
// The literal list in the SQL below, the partial-index predicate in
// schema_fact_records_indexes.go, and migration 495 must stay in
// sorted-set lockstep with this slice (the parity test enforces sorted set
// equality, not byte identity): the planner can only use the partial index
// when the query carries the same literal IN list, because a parameterized
// ANY($n::text[]) never proves the index predicate under a generic plan.
var secretsIAMTrustChainExpansionFactKinds = unionSortedFactKinds(
	factsidentity.SecretsIAMTrustChainBuildFactKinds(),
	secretsIAMTrustChainAnchorOnlyFactKinds,
)

// unionSortedFactKinds returns the sorted, de-duplicated union of two kind
// lists so the derived expansion slice has one stable order.
func unionSortedFactKinds(a []string, b []string) []string {
	out := make([]string, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// The first page and the cursor pages are separate statements on purpose:
// folding them with `$n::timestamptz IS NULL OR (observed_at, fact_id) >`
// demotes the row comparison to a filter under the generic plan the services
// get through database/sql (#6154, see facts_filtered.go).
//
// The statement drives from fact_records through the partial index
// fact_records_secrets_iam_trust_chain_idx: the literal kind IN list plus
// is_tombstone = FALSE prove the index predicate, and (observed_at, fact_id)
// matches its key order, so a page is an ordered index scan over only the
// secrets/IAM rows instead of a nested loop over every
// active generation of the full fact table (#12614). The active-generation
// check is an EXISTS probe evaluated per surviving candidate, never the
// driving join. The seed generation is excluded because ListFactsByKind
// already loaded it in full. There is no already-loaded fact_id exclusion:
// a parameter array there would cost a linear per-row compare under a
// generic plan, and a frontier pass that re-reads a row an earlier pass
// loaded is de-duped in Go by appendUniqueSecretsIAMEnvelope instead.
const secretsIAMTrustChainExpansionSelect = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
WHERE fact.domain_family = 'identity_secrets'
  AND fact.fact_kind IN (
    'aws_iam_principal',
    'aws_iam_trust_policy',
    'aws_iam_permission_policy',
    'aws_iam_policy_attachment',
    'aws_iam_permission_boundary',
    'gcp_iam_principal',
    'gcp_iam_trust_policy',
    'gcp_iam_permission_policy',
    'k8s_service_account',
    'k8s_workload_identity_use',
    'k8s_gcp_workload_identity_binding',
    'k8s_service_account_token_posture',
    'eks_irsa_annotation',
    'eks_pod_identity_association',
    'vault_auth_role',
    'vault_acl_policy',
    'vault_kv_metadata',
    'secrets_iam_coverage_warning'
  )
  AND fact.is_tombstone = FALSE
  AND EXISTS (
      SELECT 1
      FROM ingestion_scopes AS scope
      JOIN scope_generations AS generation
        ON generation.scope_id = fact.scope_id
       AND generation.generation_id = fact.generation_id
      WHERE scope.scope_id = fact.scope_id
        AND scope.active_generation_id = fact.generation_id
        AND generation.status = 'active'
  )
  AND NOT (fact.scope_id = $9 AND fact.generation_id = $10)
  AND (
      fact.payload->>'service_account_join_key' = ANY($1::text[])
      OR fact.payload->'bound_service_account_join_keys' ?| $1::text[]
      OR fact.payload->>'role_arn' = ANY($2::text[])
      OR fact.payload->>'principal_arn' = ANY($2::text[])
      OR fact.payload->'bound_aws_arns' ?| $2::text[]
      OR fact.payload->>'web_identity_subject_fingerprint' = ANY($3::text[])
      OR fact.payload->'web_identity_subject_fingerprints' ?| $3::text[]
      OR fact.payload->>'policy_join_key' = ANY($4::text[])
      OR fact.payload->'token_policy_join_keys' ?| $4::text[]
      OR fact.payload->>'kv_path_fingerprint' = ANY($5::text[])
      OR (
          fact.fact_kind = 'vault_kv_metadata'
          AND (
              (COALESCE(fact.payload->>'vault_cluster_id', '') || '|' || trim(both '/' from COALESCE(fact.payload->>'mount_path', ''))) = ANY($8::text[])
              OR (COALESCE(fact.payload->>'vault_cluster_id', '') || '|*') = ANY($8::text[])
          )
      )
      OR fact.payload->>'principal_fingerprint' = ANY($6::text[])
      OR fact.payload->>'target_principal_fingerprint' = ANY($6::text[])
      OR fact.payload->>'gcp_service_account_email_digest' = ANY($7::text[])
      OR fact.payload->>'target_service_account_email_digest' = ANY($7::text[])
      OR (
          fact.fact_kind = 'vault_auth_role'
          AND lower(COALESCE(fact.payload->>'auth_method', '')) = 'gcp'
          AND jsonb_typeof(fact.payload->'bound_gcp_service_accounts') = 'array'
          AND jsonb_array_length(fact.payload->'bound_gcp_service_accounts') > 0
          AND cardinality($7::text[]) > 0
      )
      OR fact.payload->>'gcp_workload_identity_subject_fingerprint' = ANY($3::text[])
  )
`

const listActiveSecretsIAMTrustChainFactsQuery = secretsIAMTrustChainExpansionSelect + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $11
`

const listActiveSecretsIAMTrustChainFactsCursorQuery = secretsIAMTrustChainExpansionSelect + `
  AND (fact.observed_at, fact.fact_id) > ($11::timestamptz, $12::text)
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $13
`

// LoadSecretsIAMTrustChainEvidence loads a redaction-safe source packet for the
// secrets/IAM trust-chain reducer. It starts from the triggering
// scope/generation and expands only through explicit join anchors across active
// generations. The returned Truncated stat is true only when the last allowed
// pass discovers join anchors that were never queried; a last pass that adds
// facts whose anchors were all already queried expanded fully (#12614).
func (l EvidenceLoader) LoadSecretsIAMTrustChainEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
) ([]facts.Envelope, secretsiamcontract.SecretsIAMTrustChainLoadStats, error) {
	if l.database == nil {
		return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, fmt.Errorf("fact store database is required")
	}
	if l.seedLister == nil {
		return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, fmt.Errorf("secrets/IAM seed fact lister is required")
	}
	seed, err := l.seedLister.ListFactsByKind(ctx, intent.ScopeID, intent.GenerationID, factsidentity.SecretsIAMFactKinds())
	if err != nil {
		return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, err
	}
	envelopes := make([]facts.Envelope, 0, len(seed))
	seen := map[string]struct{}{}
	for _, envelope := range seed {
		if envelope.IsTombstone {
			continue
		}
		envelopes = appendUniqueSecretsIAMEnvelope(envelopes, seen, envelope)
	}
	frontier, err := secretsIAMTrustChainAnchorsFromEnvelopes(envelopes)
	if err != nil {
		return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, err
	}
	// Frontier-only expansion (#12614): each pass queries only the anchors
	// the previous pass newly discovered. Re-expanding every accumulated
	// anchor from a null cursor re-scanned the same active generations up
	// to four times, and each scan was already too slow on its own.
	queried := emptySecretsIAMTrustChainAnchors()
	truncated := false
	passes := 0
	for pass := 0; pass < secretsIAMTrustChainMaxExpansionPasses && frontier.hasAny(); pass++ {
		passes++
		page, err := l.listActiveSecretsIAMTrustChainFacts(
			ctx, frontier, intent.ScopeID, intent.GenerationID,
		)
		if err != nil {
			return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, err
		}
		queried.merge(frontier)
		before := len(envelopes)
		for _, envelope := range page {
			if !shouldKeepExpandedSecretsIAMEnvelope(envelope, frontier, queried) {
				continue
			}
			envelopes = appendUniqueSecretsIAMEnvelope(envelopes, seen, envelope)
		}
		if len(envelopes) == before {
			break
		}
		discovered, err := secretsIAMTrustChainAnchorsFromEnvelopes(envelopes[before:])
		if err != nil {
			return nil, secretsiamcontract.SecretsIAMTrustChainLoadStats{}, err
		}
		frontier = discovered.minus(queried)
		if pass == secretsIAMTrustChainMaxExpansionPasses-1 && frontier.hasAny() {
			truncated = true
		}
	}
	return envelopes, secretsiamcontract.SecretsIAMTrustChainLoadStats{
		SeedFactCount:   len(seed),
		LoadedFactCount: len(envelopes),
		ExpansionPasses: passes,
		Truncated:       truncated,
	}, nil
}

func (l EvidenceLoader) listActiveSecretsIAMTrustChainFacts(
	ctx context.Context,
	anchors secretsIAMTrustChainAnchors,
	seedScopeID string,
	seedGenerationID string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := l.listActiveSecretsIAMTrustChainFactsPage(
			ctx, anchors, seedScopeID, seedGenerationID, cursorObservedAt, cursorFactID,
		)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}
		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func (l EvidenceLoader) listActiveSecretsIAMTrustChainFactsPage(
	ctx context.Context,
	anchors secretsIAMTrustChainAnchors,
	seedScopeID string,
	seedGenerationID string,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	args := []any{
		anchors.serviceAccountJoinKeys.values(),
		anchors.roleARNs.values(),
		anchors.webIdentitySubjectFingerprints.values(),
		anchors.vaultPolicyJoinKeys.values(),
		anchors.vaultKVPathFingerprints.values(),
		anchors.gcpPrincipalFingerprints.values(),
		anchors.gcpServiceAccountEmailDigests.values(),
		anchors.vaultKVClusterMounts.values(),
		seedScopeID,
		seedGenerationID,
	}
	query := listActiveSecretsIAMTrustChainFactsQuery
	if cursorObservedAt != nil {
		query = listActiveSecretsIAMTrustChainFactsCursorQuery
		args = append(args, cursorObservedAt.UTC(), cursorFactID)
	}
	args = append(args, pgshared.ListFactsByKindPageSize)
	rows, err := l.database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active secrets/IAM trust-chain facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active secrets/IAM trust-chain facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active secrets/IAM trust-chain facts: %w", err)
	}
	return loaded, nil
}

type secretsIAMTrustChainAnchors struct {
	serviceAccountJoinKeys         stringSet
	roleARNs                       stringSet
	webIdentitySubjectFingerprints stringSet
	vaultPolicyJoinKeys            stringSet
	vaultKVPathFingerprints        stringSet
	vaultKVClusterMounts           stringSet
	gcpPrincipalFingerprints       stringSet
	gcpServiceAccountEmailDigests  stringSet
}

func emptySecretsIAMTrustChainAnchors() secretsIAMTrustChainAnchors {
	return secretsIAMTrustChainAnchors{
		serviceAccountJoinKeys:         stringSet{},
		roleARNs:                       stringSet{},
		webIdentitySubjectFingerprints: stringSet{},
		vaultPolicyJoinKeys:            stringSet{},
		vaultKVPathFingerprints:        stringSet{},
		vaultKVClusterMounts:           stringSet{},
		gcpPrincipalFingerprints:       stringSet{},
		gcpServiceAccountEmailDigests:  stringSet{},
	}
}

func (a *secretsIAMTrustChainAnchors) merge(other secretsIAMTrustChainAnchors) {
	a.serviceAccountJoinKeys.addAll(other.serviceAccountJoinKeys.values())
	a.roleARNs.addAll(other.roleARNs.values())
	a.webIdentitySubjectFingerprints.addAll(other.webIdentitySubjectFingerprints.values())
	a.vaultPolicyJoinKeys.addAll(other.vaultPolicyJoinKeys.values())
	a.vaultKVPathFingerprints.addAll(other.vaultKVPathFingerprints.values())
	a.vaultKVClusterMounts.addAll(other.vaultKVClusterMounts.values())
	a.gcpPrincipalFingerprints.addAll(other.gcpPrincipalFingerprints.values())
	a.gcpServiceAccountEmailDigests.addAll(other.gcpServiceAccountEmailDigests.values())
}

func (a secretsIAMTrustChainAnchors) minus(other secretsIAMTrustChainAnchors) secretsIAMTrustChainAnchors {
	return secretsIAMTrustChainAnchors{
		serviceAccountJoinKeys:         a.serviceAccountJoinKeys.minus(other.serviceAccountJoinKeys),
		roleARNs:                       a.roleARNs.minus(other.roleARNs),
		webIdentitySubjectFingerprints: a.webIdentitySubjectFingerprints.minus(other.webIdentitySubjectFingerprints),
		vaultPolicyJoinKeys:            a.vaultPolicyJoinKeys.minus(other.vaultPolicyJoinKeys),
		vaultKVPathFingerprints:        a.vaultKVPathFingerprints.minus(other.vaultKVPathFingerprints),
		vaultKVClusterMounts:           a.vaultKVClusterMounts.minus(other.vaultKVClusterMounts),
		gcpPrincipalFingerprints:       a.gcpPrincipalFingerprints.minus(other.gcpPrincipalFingerprints),
		gcpServiceAccountEmailDigests:  a.gcpServiceAccountEmailDigests.minus(other.gcpServiceAccountEmailDigests),
	}
}

func secretsIAMTrustChainAnchorsFromEnvelopes(envelopes []facts.Envelope) (secretsIAMTrustChainAnchors, error) {
	anchors := emptySecretsIAMTrustChainAnchors()
	for _, envelope := range envelopes {
		if err := anchors.addEnvelope(envelope); err != nil {
			return secretsIAMTrustChainAnchors{}, err
		}
	}
	return anchors, nil
}

func (a secretsIAMTrustChainAnchors) hasAny() bool {
	return len(a.serviceAccountJoinKeys) > 0 ||
		len(a.roleARNs) > 0 ||
		len(a.webIdentitySubjectFingerprints) > 0 ||
		len(a.vaultPolicyJoinKeys) > 0 ||
		len(a.vaultKVPathFingerprints) > 0 ||
		len(a.vaultKVClusterMounts) > 0 ||
		len(a.gcpPrincipalFingerprints) > 0 ||
		len(a.gcpServiceAccountEmailDigests) > 0
}

func appendUniqueSecretsIAMEnvelope(
	envelopes []facts.Envelope,
	seen map[string]struct{},
	envelope facts.Envelope,
) []facts.Envelope {
	factID := strings.TrimSpace(envelope.FactID)
	if factID == "" {
		return envelopes
	}
	if _, ok := seen[factID]; ok {
		return envelopes
	}
	seen[factID] = struct{}{}
	return append(envelopes, envelope)
}

type stringSet map[string]struct{}

func (s stringSet) add(value string) {
	value = strings.TrimSpace(value)
	if value != "" {
		s[value] = struct{}{}
	}
}

func (s stringSet) addAll(values []string) {
	for _, value := range values {
		s.add(value)
	}
}

func (s stringSet) minus(other stringSet) stringSet {
	out := stringSet{}
	for value := range s {
		if _, ok := other[value]; !ok {
			out[value] = struct{}{}
		}
	}
	return out
}

func (s stringSet) values() []string {
	out := make([]string, 0, len(s))
	for value := range s {
		out = append(out, value)
	}
	slices.Sort(out)
	return out
}
