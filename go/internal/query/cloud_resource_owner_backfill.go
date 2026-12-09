// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

const (
	cloudResourceBackfillDefaultPageSize = 500
	// Backfilled rows describe graph state written before the owner ledger was
	// available. A minimum order key preserves that state without letting a
	// migration race overwrite any real reducer contribution, whose observed-at
	// timestamp is always greater than this sentinel.
	cloudResourceBackfillMinimumOrderKeyPrefix = ownerstore.GraphNodeOwnerBackfillMinimumOrderKeyPrefix
)

const cloudResourceOwnerBackfillProjection = `
       n.uid AS uid,
       n.id AS id,
       n.arn AS arn,
       n.resource_id AS resource_id,
       n.resource_type AS resource_type,
       n.name AS name,
       n.state AS state,
       n.account_id AS account_id,
       n.region AS region,
       n.service_kind AS service_kind,
       n.correlation_anchors AS correlation_anchors,
       n.service_anchor_status AS service_anchor_status,
       n.service_anchor_source AS service_anchor_source,
       n.service_anchor_reason AS service_anchor_reason,
       n.service_anchor_names AS service_anchor_names,
       n.service_anchor_name_tokens AS service_anchor_name_tokens,
       n.workload_id AS workload_id,
       n.service_name AS service_name,
       n.imds_v2_required AS imds_v2_required,
       n.imds_http_endpoint AS imds_http_endpoint,
       n.imds_http_put_hop_limit AS imds_http_put_hop_limit,
       n.user_data_present AS user_data_present,
       n.detailed_monitoring_enabled AS detailed_monitoring_enabled,
       n.ebs_optimized AS ebs_optimized,
       n.public_ip_associated AS public_ip_associated,
       n.instance_profile_arn AS instance_profile_arn,
       n.tenancy AS tenancy,
       n.nitro_enclave_enabled AS nitro_enclave_enabled,
       n.source_fact_id AS source_fact_id,
       n.stable_fact_key AS stable_fact_key,
       n.source_system AS source_system,
       n.source_record_id AS source_record_id,
       n.source_confidence AS source_confidence,
       n.collector_kind AS collector_kind,
       n.evidence_source AS evidence_source`

// cloudResourceOwnerBackfillPageQuery serves every backfill page, including
// the first, with the same keyset predicate on n.uid. The first page passes
// an empty $after_uid so the predicate is always present: on NornicDB,
// `ORDER BY n.uid LIMIT $limit` with no uid range predicate scans the label
// and runs a top-k whose cost grows with LIMIT (29.5s to 45.9s for 500 rows
// over 150k nodes against the 10s graph-read deadline, #6842), while the
// fenced page was served from Eshu's nornicdb_cloud_resource_uid_lookup index
// in well under a second on the pre-1.5 backend (that separate index retired
// in #11535; on 1.5.x the cloud_resource_uid_unique backing index serves
// equality lookups while the fenced range page label-scans — measured
// 2026-11-26 over 150k nodes, see the scale test). The fence excludes a
// node whose uid is not a non-empty string (null, empty, or a non-string
// value compares as null); the ledger cannot key such a node and it used to
// abort startup as an unattributable row, and every production CloudResource
// node is MERGEd on a non-empty composed uid. See
// docs/public/reference/nornicdb-order-limit-pitfalls.md, "ORDER BY Plus LIMIT
// Without A Range Predicate On The Sort Key".
const cloudResourceOwnerBackfillPageQuery = `
MATCH (n:CloudResource)
WHERE n.uid > $after_uid
RETURN ` + cloudResourceOwnerBackfillProjection + `
ORDER BY n.uid
LIMIT $limit`

// CloudResourceOwnerBackfillStore is the durable migration seam used to seed
// graph_node_owner before the indexed cloud-resource read path is exposed.
type CloudResourceOwnerBackfillStore interface {
	IsCloudResourceBackfillComplete(context.Context) (bool, error)
	SeedExistingGraphNodeOwners(context.Context, []ownerstore.GraphNodeOwnerEntry, time.Time) error
	MarkCloudResourceBackfillComplete(context.Context, time.Time) error
}

// CloudResourceOwnerBackfiller copies existing CloudResource graph rows into
// graph_node_owner once. It preserves the graph row as-is and assigns a minimum
// order key so concurrent or later reducer writes always win through the normal
// max-order-key gate.
type CloudResourceOwnerBackfiller struct {
	Graph    GraphQuery
	Store    CloudResourceOwnerBackfillStore
	PageSize int
	Now      func() time.Time
}

// BackfillCloudResourceOwnerLedger seeds graph_node_owner from the CloudResource
// rows that already exist in the graph.
//
// It has no production caller since the in-tree API startup path was removed
// (a012da4557), and no reader gates on its completion marker. The reducer's
// live graph writes keep the ledger complete on a fresh install, and the first
// page of its graph scan can exceed the graph read deadline on a large graph
// (#6797). #11196 records
// the assessment; the infra read model backfill, which the reducer now runs,
// is a separate component (#11196).
func BackfillCloudResourceOwnerLedger(ctx context.Context, db *sql.DB, graph GraphQuery) error {
	if db == nil {
		return fmt.Errorf("cloud resource owner backfill database is required")
	}
	store := ownerstore.NewGraphNodeOwnerBackfillStore(postgres.SQLDB{DB: db})
	return (CloudResourceOwnerBackfiller{Graph: graph, Store: store}).Backfill(ctx)
}

// Backfill seeds every existing CloudResource row before recording durable
// completion. A partial failure never marks completion, so the next startup
// retries the idempotent, monotonic seed.
func (b CloudResourceOwnerBackfiller) Backfill(ctx context.Context) error {
	if b.Graph == nil {
		return fmt.Errorf("cloud resource owner backfill graph is required")
	}
	if b.Store == nil {
		return fmt.Errorf("cloud resource owner backfill store is required")
	}
	complete, err := b.Store.IsCloudResourceBackfillComplete(ctx)
	if err != nil {
		return fmt.Errorf("check cloud resource owner backfill completion: %w", err)
	}
	if complete {
		return nil
	}

	pageSize := b.PageSize
	if pageSize <= 0 {
		pageSize = cloudResourceBackfillDefaultPageSize
	}
	now := time.Now().UTC()
	if b.Now != nil {
		now = b.Now().UTC()
	}

	afterUID := ""
	started := time.Now()
	pagesSeeded := 0
	rowsSeeded := 0
	for {
		rows, err := b.Graph.Run(ctx, cloudResourceOwnerBackfillPageQuery, map[string]any{
			"after_uid": afterUID,
			"limit":     pageSize,
		})
		if err != nil {
			return fmt.Errorf("enumerate existing cloud resources after %q: %w", afterUID, err)
		}
		if len(rows) == 0 {
			break
		}

		entries, err := cloudResourceBackfillEntries(rows)
		if err != nil {
			return err
		}
		if err := b.Store.SeedExistingGraphNodeOwners(ctx, entries, now); err != nil {
			return fmt.Errorf("seed existing cloud resource owners: %w", err)
		}
		pagesSeeded++
		rowsSeeded += len(entries)
		afterUID = entries[len(entries)-1].UID
		if len(rows) < pageSize {
			break
		}
	}

	if err := b.Store.MarkCloudResourceBackfillComplete(ctx, now); err != nil {
		return fmt.Errorf("mark cloud resource owner backfill complete: %w", err)
	}
	slog.InfoContext(
		ctx,
		"cloud resource owner ledger backfill complete",
		"pages_seeded", pagesSeeded,
		"rows_seeded", rowsSeeded,
		"duration_seconds", time.Since(started).Seconds(),
	)
	return nil
}

func cloudResourceBackfillEntries(rows []map[string]any) ([]ownerstore.GraphNodeOwnerEntry, error) {
	entries := make([]ownerstore.GraphNodeOwnerEntry, 0, len(rows))
	previousUID := ""
	for _, graphRow := range rows {
		uid := strings.TrimSpace(StringVal(graphRow, "uid"))
		factID := strings.TrimSpace(StringVal(graphRow, "source_fact_id"))
		resourceType := strings.TrimSpace(StringVal(graphRow, "resource_type"))
		if uid == "" || factID == "" || resourceType == "" {
			return nil, fmt.Errorf(
				"cloud resource owner backfill row requires uid, resource_type, and source_fact_id: uid=%q resource_type=%q source_fact_id=%q",
				uid, resourceType, factID,
			)
		}
		if previousUID != "" && uid <= previousUID {
			return nil, fmt.Errorf("cloud resource owner backfill rows are not strictly ordered: %q after %q", uid, previousUID)
		}
		winningRow := clonePresentCloudResourceBackfillFields(graphRow)
		winningRow["uid"] = uid
		winningRow["source_order_key"] = cloudResourceBackfillMinimumOrderKeyPrefix + factID
		encoded, err := json.Marshal(winningRow)
		if err != nil {
			return nil, fmt.Errorf("encode cloud resource owner backfill row %q: %w", uid, err)
		}
		entries = append(entries, ownerstore.GraphNodeOwnerEntry{
			UID:            uid,
			SourceOrderKey: cloudResourceBackfillMinimumOrderKeyPrefix + factID,
			WinningRow:     encoded,
		})
		previousUID = uid
	}
	return entries, nil
}

func clonePresentCloudResourceBackfillFields(row map[string]any) map[string]any {
	cloned := make(map[string]any, len(row)+1)
	for key, value := range row {
		if value != nil {
			cloned[key] = value
		}
	}
	return cloned
}

func (s *PostgresCloudResourceListStore) loadCloudResourceRepoMatches(
	ctx context.Context,
	owningRepoID, provider, resourceType, accountID string,
	allScopes bool,
	allowedRepositoryIDs, allowedScopeIDs []string,
) (cloudResourceFactMatches, error) {
	if owningRepoID == "" || (!allScopes && !slices.Contains(allowedRepositoryIDs, owningRepoID)) {
		return cloudResourceFactMatches{}, nil
	}
	type repoMatchRow struct{ uid, arn string }
	args := make([]any, 0, 8)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	repoArg := bind(owningRepoID)
	gitScopes := []string{owningRepoID}
	if !strings.HasPrefix(owningRepoID, querycontract.GitRepositoryScopePrefix) {
		gitScopes = append(gitScopes, querycontract.GitRepositoryScopePrefix+owningRepoID)
	}
	gitScopeArg := bind(gitScopes)
	auth := cloudResourceActiveFactAuth(allScopes, allowedRepositoryIDs, allowedScopeIDs, bind)

	var optPreds []string
	if provider != "" {
		pArg := bind(cloudResourceProviderCollectorKinds(provider))
		optPreds = append(optPreds, "AND (NULLIF(BTRIM(fact.payload->>'provider'), '') IS NULL OR fact.payload->>'provider' = ANY("+pArg+"::text[]) OR fact.collector_kind = ANY("+pArg+"::text[]))")
	}
	if resourceType != "" {
		rtArg := bind(resourceType)
		optPreds = append(optPreds, "AND (NULLIF(BTRIM(fact.payload->>'resource_type'), '') IS NULL OR fact.payload->>'resource_type' = "+rtArg+")")
	}
	if accountID != "" {
		acctArg := bind(accountID)
		optPreds = append(optPreds, "AND (NULLIF(BTRIM(fact.payload->>'account_id'), '') IS NULL OR fact.payload->>'account_id' = "+acctArg+")")
	}
	optSQL := strings.Join(optPreds, " ")

	q := `SELECT DISTINCT COALESCE(NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), ''), '') AS uid,
       COALESCE(` + cloudResourceIdentityRawIdentityExpr("fact.") + `, '') AS arn
` + cloudResourceActiveFactJoinAs("fact") + `
WHERE fact.fact_kind = 'reducer_cloud_resource_identity'
  AND (fact.payload->>'owning_repo_id' = ` + repoArg + ` OR fact.payload->>'config_repo_id' = ` + repoArg + `)
  ` + cloudResourceActiveFactWhereAs("fact") + auth + ` ` + optSQL + `
UNION ALL
SELECT COALESCE(NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), ''), ''),
       COALESCE(NULLIF(BTRIM(fact.payload->>'arn'), ''), ` + cloudResourceIdentityRawIdentityExpr("fact.") + `, '')
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id AND generation.status = 'active'
JOIN fact_records AS fact ON fact.scope_id = scope.scope_id AND fact.generation_id = scope.active_generation_id
WHERE fact.fact_kind IN ('reducer_aws_cloud_runtime_drift_finding', 'reducer_multi_cloud_runtime_drift_finding')
  AND fact.is_tombstone = FALSE
  AND (
    fact.payload->>'owning_repo_id' = ` + repoArg + `
    OR fact.payload->>'config_repo_id' = ` + repoArg + `
    OR EXISTS (
      SELECT 1 FROM jsonb_array_elements(COALESCE(fact.payload->'evidence', '[]'::jsonb)) AS ev
      WHERE ev->>'evidence_type' = 'terraform_config_resource' AND ev->>'scope_id' = ANY(` + gitScopeArg + `::text[])
    )
  )` + auth + `
UNION ALL
SELECT ''::text, COALESCE(` + cloudResourceTFStateIdentityExpr("fact") + `, '')
` + cloudResourceActiveFactJoinAs("fact") + `
WHERE fact.fact_kind = 'terraform_state_resource'
  AND (` + cloudResourceTFStateIdentityExpr("fact") + `) IS NOT NULL
  AND COALESCE(NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'repo_id'), ''), '') = ` + repoArg + `
  ` + cloudResourceActiveFactWhereAs("fact") + auth

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return cloudResourceFactMatches{}, fmt.Errorf("select cloud resources by owning repo: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var matched []repoMatchRow
	for rows.Next() {
		var r repoMatchRow
		if err := rows.Scan(&r.uid, &r.arn); err != nil {
			return cloudResourceFactMatches{}, fmt.Errorf("scan owning repo match row: %w", err)
		}
		matched = append(matched, r)
	}
	if err := rows.Err(); err != nil {
		return cloudResourceFactMatches{}, fmt.Errorf("iterate owning repo match rows: %w", err)
	}

	stateARNs, err := s.loadOwnedStateSnapshotARNs(ctx, owningRepoID, allScopes, allowedRepositoryIDs, allowedScopeIDs)
	if err != nil {
		return cloudResourceFactMatches{}, err
	}

	seenUID := map[string]struct{}{}
	seenARN := map[string]struct{}{}
	var matches cloudResourceFactMatches
	for _, r := range matched {
		if r.uid != "" {
			if _, ok := seenUID[r.uid]; !ok {
				seenUID[r.uid] = struct{}{}
				matches.repoUIDs = append(matches.repoUIDs, r.uid)
			}
		}
		if r.arn != "" {
			if _, ok := seenARN[r.arn]; !ok {
				seenARN[r.arn] = struct{}{}
				matches.repoARNs = append(matches.repoARNs, r.arn)
			}
		}
	}
	for _, arn := range stateARNs {
		if _, ok := seenARN[arn]; !ok {
			seenARN[arn] = struct{}{}
			matches.repoARNs = append(matches.repoARNs, arn)
		}
	}
	return matches, nil
}

func (s *PostgresCloudResourceListStore) loadOwnedStateSnapshotARNs(
	ctx context.Context,
	owningRepoID string,
	allScopes bool,
	allowedRepoIDs, allowedScopeIDs []string,
) ([]string, error) {
	args := make([]any, 0, 2)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	auth := ""
	if !allScopes {
		auth = cloudResourceActiveFactAuth(false, allowedRepoIDs, allowedScopeIDs, bind)
	}
	snapSQL := `SELECT DISTINCT ON (fact.scope_id)
       fact.scope_id,
       COALESCE(NULLIF(BTRIM(fact.payload->>'backend_kind'), ''), ''),
       COALESCE(NULLIF(BTRIM(fact.payload->>'scope_locator_hash'), ''), NULLIF(BTRIM(fact.payload->>'locator_hash'), ''), split_part(fact.scope_id, ':', 3))
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id AND generation.status = 'active'
JOIN fact_records AS fact ON fact.scope_id = scope.scope_id AND fact.generation_id = scope.active_generation_id
WHERE fact.fact_kind = 'terraform_state_snapshot' AND fact.is_tombstone = FALSE` + auth + `
ORDER BY fact.scope_id, fact.observed_at DESC, fact.fact_id DESC`

	snapRows, err := s.db.QueryContext(ctx, snapSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("select active state snapshots for owning repo: %w", err)
	}
	defer func() { _ = snapRows.Close() }()

	type snapKey struct{ scopeID, backend, locator string }
	var snaps []snapKey
	var keys []tfstatebackend.BackendLocatorKey
	for snapRows.Next() {
		var sk snapKey
		if err := snapRows.Scan(&sk.scopeID, &sk.backend, &sk.locator); err != nil {
			return nil, fmt.Errorf("scan state snapshot key: %w", err)
		}
		if sk.backend != "" && sk.locator != "" {
			snaps = append(snaps, sk)
			keys = append(keys, tfstatebackend.BackendLocatorKey{BackendKind: sk.backend, LocatorHash: sk.locator})
		}
	}
	if err := snapRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate state snapshot keys: %w", err)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	resolved, err := tfstatebackend.NewResolver(tfstate.PostgresTerraformBackendQuery{DB: s.db}).ResolveConfigCommitsForBackends(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("resolve state backend owners: %w", err)
	}
	var ownedScopes []string
	for _, sk := range snaps {
		res := resolved[tfstatebackend.BackendLocatorKey{BackendKind: sk.backend, LocatorHash: sk.locator}]
		if res.Err == nil && strings.TrimSpace(res.Anchor.RepoID) == owningRepoID {
			ownedScopes = append(ownedScopes, sk.scopeID)
		}
	}
	if len(ownedScopes) == 0 {
		return nil, nil
	}
	arnRows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT `+cloudResourceTFStateIdentityExpr("fact")+`
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id AND generation.status = 'active'
JOIN fact_records AS fact ON fact.scope_id = scope.scope_id AND fact.generation_id = scope.active_generation_id
WHERE fact.fact_kind = 'terraform_state_resource'
  AND fact.scope_id = ANY($1::text[])
  AND fact.is_tombstone = FALSE
  AND COALESCE(NULLIF(btrim(fact.payload->>'mode'), ''), 'managed') = 'managed'
  AND (`+cloudResourceTFStateIdentityExpr("fact")+`) IS NOT NULL`, ownedScopes)
	if err != nil {
		return nil, fmt.Errorf("select owned state resource arns: %w", err)
	}
	defer func() { _ = arnRows.Close() }()

	var arns []string
	for arnRows.Next() {
		var arn string
		if err := arnRows.Scan(&arn); err != nil {
			return nil, fmt.Errorf("scan owned state resource arn: %w", err)
		}
		arns = append(arns, arn)
	}
	return arns, arnRows.Err()
}

func allowsOwningRepoID(allScopes bool, allowedRepositoryIDs []string, repoID string) bool {
	if repoID == "" {
		return false
	}
	if allScopes {
		return true
	}
	return slices.Contains(allowedRepositoryIDs, repoID)
}

func canonicalRepoFromDriftScope(scopeID string) string {
	if repoID := querycontract.CanonicalRepositoryIDForScopeID(scopeID); repoID != "" {
		return repoID
	}
	trimmed := strings.TrimSpace(scopeID)
	if strings.HasPrefix(trimmed, "repository:") {
		return trimmed
	}
	return ""
}
