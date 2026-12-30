// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgactivation "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Producer-activation dependency index (#7635). When a scope that produces
// evidence for the correlation domains activates a new generation with no
// later ingestion commit, the epoch whole pass never runs and the consumers
// keep the answer they computed against the producer's old generation.
// projectorqueue.ProjectorQueue.Ack owes one producer_activation_obligations row for the
// activation; the settle below reopens the succeeded consumer items that
// wait on the owed generation. The epoch whole pass is unchanged.
//
// Per-domain table (arbiter rulings, #7635). Producer evidence is what Ack
// probes; linkage is what the settle reopens; staleness bounds both to items
// that completed before the obligation was owed.
//
//   - container_image_identity. Producer: the activated generation carries
//     identity-filter facts (the loader's verbatim filter). Linkage: the
//     consumer scope's active OCI keys (digests; repo_key+tag pairs)
//     intersect the owed generation's keys. Rationale: identity joins every
//     consumer image against the global active manifest set, so only a key
//     intersection proves the owed generation could change the answer.
//   - kubernetes_correlation_materialization. Same producer and linkage as
//     identity: the materializer resolves live image references through the
//     same shared loader. Pod image_refs, container images and CRI-resolved
//     digests are parsed with the ParseContainerImageRef mirror.
//   - aws_cloud_runtime_drift and cloud_inventory_admission (AWS-ARN linkage).
//     Producer: the activated generation carries terraform_state_resource facts
//     with a joinable ARN (state leg) or terraform_backends parser facts (config
//     leg, #11392: a repo snapshot moving the anchor the drift reader resolves).
//     Linkage: the consumer item's own generation holds aws_resource ARNs
//     intersecting the owed ARNs on the state leg; on the config leg the two-hop
//     in ingestion_producer_activation_config.go (owed backend kinds, owned
//     state scopes, intersecting AWS ARNs) with the same intersection semantics.
//     Note: this producer-activation linkage covers AWS ARNs only; GCP and Azure
//     management_origin convergence on query reads is also bridged directly from
//     active terraform_state_resource rows via migration 441.
//     cloud_inventory_admission is intentionally excluded from whole-corpus
//     CrossScopeCorrelationReopenDomains() so repo maintenance sweeps never
//     reopen the fleet's cloud_inventory_admission items or trip #6887 retract
//     fences; only targeted producer activation reopens it. Readiness defers
//     drift only before success, so the post-success race still needs this
//     reopen; the staleness conjunct keeps readiness from paying twice (an item
//     that completed after the obligation already read the new state).
//   - deployable_unit_correlation. No producer obligation. DU reads active
//     resolved relationships touching its candidate repos as source OR
//     target, and the #7584 consumer's targeted pass already reopens those
//     domains over the relationship-evidence closure (owed plus evidence
//     sources touching an owed repository), which covers both endpoints'
//     partitions symmetrically. A second reopen would pay the cost twice.
//
// Cost: each settle reads the owed generation's keys once, then probes the
// floored candidates' scopes only (correlated EXISTS against the key
// arrays), never the corpus, so bulk import costs O(keys + dependents),
// not O(Acks x domain). Every listing derives from the shipped correlation
// listing, keeping its replay floor and failed-generation exclusion: the
// settle cannot resurrect the superseded-generation churn #7637 removed.

// producerSettleOwner and producerSettleLease identify the package-level
// settle driver's claims. The resolution-engine runner claims under its own
// owner when wired.
const (
	producerSettleOwner = "producer-activation-settle"
	producerSettleLease = time.Minute
)

// ErrProducerLeaseLost reports that the producer obligation lease expired
// while the settle held its transaction. The transaction rolled back, so the
// reopen did not survive, and the next owner repeats it.
var ErrProducerLeaseLost = fmt.Errorf("producer activation obligation lease expired during settle")

// GenerationCarriesProducerEvidence reports whether the generation carries
// evidence a correlation consumer reads: identity-filter facts or
// terraform_state_resource facts with a joinable ARN. The producer settle
// calls it once per obligation; it is one generation-anchored EXISTS probe
// (TestProducerEvidenceProbeCostLive pins the plan). It must stay out of
// the Ack transaction: it plans in ~8.4 ms per call through the Go driver
// (F1), so Ack owes unconditionally and the settle retires non-producers as
// inapplicable instead.
func GenerationCarriesProducerEvidence(ctx context.Context, queryer db.Queryer, scopeID, generationID string) (bool, error) {
	rows, err := queryer.QueryContext(ctx, pgactivation.ProducerEvidenceExistsQuery, scopeID, generationID)
	if err != nil {
		return false, fmt.Errorf("probe producer evidence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("probe producer evidence: %w", err)
		}
		return false, fmt.Errorf("probe producer evidence: no rows returned")
	}
	var carries bool
	if err := rows.Scan(&carries); err != nil {
		return false, fmt.Errorf("probe producer evidence: scan: %w", err)
	}
	return carries, rows.Err()
}

// producerOCIKeySet is the owed generation's OCI linkage keys, split for the
// listing's array parameters: every non-null digest, plus the (repo_key,
// tag) pairs in lockstep for rows carrying both.
type producerOCIKeySet struct {
	digests   []string
	pairRepos []string
	pairTags  []string
}

// listProducerOwedOCIKeys reads the owed generation's OCI linkage keys in
// one probe. It returns empty (non-nil) slices when the generation extracts
// no keys, so the listing matches nothing.
func listProducerOwedOCIKeys(ctx context.Context, queryer db.Queryer, scopeID, generationID string) (producerOCIKeySet, error) {
	rows, err := queryer.QueryContext(ctx, pgactivation.ProducerOwedOCIKeysQuery, scopeID, generationID)
	if err != nil {
		return producerOCIKeySet{}, fmt.Errorf("list producer owed OCI keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	keys := producerOCIKeySet{digests: []string{}, pairRepos: []string{}, pairTags: []string{}}
	for rows.Next() {
		var repo, tag, digest sql.NullString
		if err := rows.Scan(&repo, &tag, &digest); err != nil {
			return producerOCIKeySet{}, fmt.Errorf("list producer owed OCI keys: scan: %w", err)
		}
		if digest.Valid {
			keys.digests = append(keys.digests, digest.String)
		}
		if repo.Valid && tag.Valid {
			keys.pairRepos = append(keys.pairRepos, repo.String)
			keys.pairTags = append(keys.pairTags, tag.String)
		}
	}
	if err := rows.Err(); err != nil {
		return producerOCIKeySet{}, fmt.Errorf("list producer owed OCI keys: %w", err)
	}
	return keys, nil
}

// listProducerOwedDriftARNs reads the owed generation's distinct Terraform
// ARNs in one probe. It returns an empty (non-nil) slice when the
// generation carries none, so the listing matches nothing.
func listProducerOwedDriftARNs(ctx context.Context, queryer db.Queryer, scopeID, generationID string) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, pgactivation.ProducerOwedDriftARNsQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list producer owed drift ARNs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	arns := []string{}
	for rows.Next() {
		var arn sql.NullString
		if err := rows.Scan(&arn); err != nil {
			return nil, fmt.Errorf("list producer owed drift ARNs: scan: %w", err)
		}
		if arn.Valid {
			arns = append(arns, arn.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list producer owed drift ARNs: %w", err)
	}
	return arns, nil
}

// SettleProducerActivations claims every open producer-activation obligation
// and settles each: it reopens the succeeded consumer items that wait on the
// owed producer generation and completes the obligation under the claim
// fence. It reports reopened rows by consumer domain. A second call settles
// nothing: completed obligations stay terminal and the reopen only
// transitions rows still succeeded, so the effect is exactly-once per
// producer activation.
func SettleProducerActivations(ctx context.Context, database *sql.DB) (map[string]int, error) {
	if database == nil {
		return nil, fmt.Errorf("settle producer activations: database is required")
	}
	store := NewIngestionStore(pgshared.SQLDB{DB: database})
	totals := make(map[string]int)
	for {
		claimed, counts, err := store.SettleOneProducerActivation(ctx, producerSettleOwner, producerSettleLease)
		if err != nil {
			return nil, err
		}
		if !claimed {
			return totals, nil
		}
		for domain, n := range counts {
			totals[domain] += n
		}
	}
}

// producerActivationDB combines the ingestion store's query surface with its
// transaction beginner for the activation Store.
type producerActivationDB struct {
	db.ExecQueryer
	db.Beginner
}

// producerActivationStore returns the activation Store over the ingestion
// store's database, or an error when the store cannot begin transactions.
func (s IngestionStore) producerActivationStore() (activation.Store, error) {
	if s.database == nil || s.beginner == nil {
		return activation.Store{}, fmt.Errorf("settle producer activation: ingestion store db is required")
	}
	return activation.NewStore(producerActivationDB{s.database, s.beginner}), nil
}

// SettleOneProducerActivation claims the oldest open producer-activation
// obligation for owner and settles it. It reports false when nothing was
// claimable. The resolution-engine runner calls Claim and
// SettleClaimedProducerActivation separately so it can run maintenance
// between them; this combines both steps for simple callers.
func (s IngestionStore) SettleOneProducerActivation(ctx context.Context, owner string, lease time.Duration) (bool, map[string]int, error) {
	store, err := s.producerActivationStore()
	if err != nil {
		return false, nil, err
	}
	claimed, err := store.ClaimProducerActivation(ctx, owner, lease)
	if err != nil {
		return false, nil, err
	}
	if claimed == nil {
		return false, nil, nil
	}
	counts, _, err := s.SettleClaimedProducerActivation(ctx, *claimed)
	if err != nil {
		return false, nil, err
	}
	return true, counts, nil
}

// precomputedProducerDomainReopen holds one consumer domain's deduplicated,
// ascending byte-ordered (COLLATE "C", L1) candidate work_item_ids computed
// during Phase 1 before the write transaction opens (#13138).
type precomputedProducerDomainReopen struct {
	domain       reducercontract.Domain
	candidateIDs []string
}

type producerSettlePlan struct {
	carries bool
	groups  []precomputedProducerDomainReopen
}

// precomputeProducerSettlePlan runs all read-only fact_records and
// scope_replay_floor scans outside the settle write transaction (#13138).
//
// Owed-at invariant: every dependent listing bounds consumer work items by
// work.CreatedAt (items already succeeded before the obligation was owed), and
// reducer re-runs remain the convergence authority. Running these scans
// auto-commit without row locks therefore preserves settle completeness while
// keeping Phase 2 write locks bounded to the reopen and lease-fence writes.
func precomputeProducerSettlePlan(
	ctx context.Context,
	queryer db.Queryer,
	work activation.ProducerObligation,
) (producerSettlePlan, error) {
	carries, err := GenerationCarriesProducerEvidence(ctx, queryer, work.ScopeID, work.GenerationID)
	if err != nil || !carries {
		return producerSettlePlan{}, err
	}
	ociKeys, err := listProducerOwedOCIKeys(ctx, queryer, work.ScopeID, work.GenerationID)
	if err != nil {
		return producerSettlePlan{}, err
	}
	driftARNs, err := listProducerOwedDriftARNs(ctx, queryer, work.ScopeID, work.GenerationID)
	if err != nil {
		return producerSettlePlan{}, err
	}
	configKinds, err := pgactivation.ListProducerOwedConfigKinds(ctx, queryer, work.ScopeID, work.GenerationID)
	if err != nil {
		return producerSettlePlan{}, err
	}
	type dependentListing struct {
		query string
		args  []any
	}
	ociArgs := []any{work.CreatedAt, ociKeys.digests, ociKeys.pairRepos, ociKeys.pairTags}
	driftListings := []dependentListing{
		{query: pgactivation.ListProducerDependentDriftItemsQuery, args: []any{work.CreatedAt, driftARNs}},
		{query: pgactivation.ListProducerDependentDriftItemsByConfigQuery, args: []any{work.CreatedAt, configKinds}},
	}
	domainGroups := []struct {
		domain   reducercontract.Domain
		listings []dependentListing
	}{
		{domain: reducercontract.DomainKubernetesCorrelationMaterialization, listings: []dependentListing{{query: pgactivation.ListProducerDependentOCIItemsQuery, args: ociArgs}}},
		{domain: reducercontract.DomainContainerImageIdentity, listings: []dependentListing{{query: pgactivation.ListProducerDependentOCIItemsQuery, args: ociArgs}}},
		{domain: reducercontract.DomainAWSCloudRuntimeDrift, listings: driftListings},
		{domain: reducercontract.DomainCloudInventoryAdmission, listings: driftListings},
	}
	plan := make([]precomputedProducerDomainReopen, 0, len(domainGroups))
	for _, group := range domainGroups {
		var candidateIDs []string
		for _, listing := range group.listings {
			ids, err := listProducerDependentItemIDs(ctx, queryer, listing.query, string(group.domain), listing.args...)
			if err != nil {
				return producerSettlePlan{}, err
			}
			candidateIDs = append(candidateIDs, ids...)
		}
		plan = append(plan, precomputedProducerDomainReopen{
			domain:       group.domain,
			candidateIDs: sortedUniqueWorkItemIDs(candidateIDs),
		})
	}
	return producerSettlePlan{carries: true, groups: plan}, nil
}

// SettleClaimedProducerActivation reopens the succeeded consumer items that
// wait on the claimed obligation's producer generation and completes the
// obligation under the caller's lease fence. A scope that moved to another
// generation retires obsolete; a generation with no producer evidence left
// retires inapplicable. It reports reopened rows by consumer domain and the
// closed settle outcome. The counts are nonzero only on a completed outcome:
// a lost lease rolls the reopen back, so a not_owner outcome reports empty
// counts and the retry counts the rows.
//
// Two-phase execution (#13138). Phase 1 runs all read-only fact_records and
// scope_replay_floor scans on s.database before opening any write transaction
// (holding zero row locks). Phase 2 opens BeginProducerSettle's short
// write-only transaction, checks active generation before !carries (so an
// obsolete generation whose facts were pruned still retires obsolete), reopens
// precomputed candidates in strict L2/L1 order, clears transitioned drift
// fingerprints, rechecks lease ownership, and commits.
//
// Lock order (#11923). Phase 2 updates the same fact_work_items rows as
// reopenMaintenanceWorkItemsInTransaction and
// ReopenTargetedMaintenanceWorkItems, so it follows maintenance lock-order
// rules L1 and L2:
//
//   - L2 (cross-domain order): shared consumer domains reopen in the canonical
//     CrossScopeCorrelationReopenDomains() subsequence order
//     (kubernetes_correlation_materialization -> container_image_identity ->
//     aws_cloud_runtime_drift), followed by producer-only
//     cloud_inventory_admission (excluded from whole/targeted maintenance).
//   - L1 (intra-domain order): every domain merges its listings (combining the
//     state and config legs of aws_cloud_runtime_drift and
//     cloud_inventory_admission), sorts candidate work_item_ids in ascending
//     byte order (sort.Strings, matching Postgres COLLATE "C"), and deduplicates
//     before locking via queue.ReopenSucceeded. Auxiliary deletes on
//     aws_drift_reopen_fingerprints are hoisted strictly after all drift
//     fact_work_items updates, in ascending work_item_id order, and only for
//     aws_cloud_runtime_drift rows that actually transitioned.
func (s IngestionStore) SettleClaimedProducerActivation(ctx context.Context, work activation.ProducerObligation) (map[string]int, activation.ProducerOutcome, error) {
	store, err := s.producerActivationStore()
	if err != nil {
		return nil, "", err
	}
	// Phase 1: precompute producer evidence, owed keys, and per-domain
	// candidate work_item_ids read-only on s.database before taking any locks.
	plan, err := precomputeProducerSettlePlan(ctx, s.database, work)
	if err != nil {
		return nil, "", err
	}
	// Phase 2: short write-only transaction (zero fact_records /
	// scope_replay_floor scans inside tx).
	settle, begun, err := store.BeginProducerSettle(ctx, work)
	if err != nil || settle == nil {
		if err != nil {
			return nil, "", err
		}
		return map[string]int{}, begun.Outcome, nil
	}
	defer settle.Rollback()
	if !settle.IsActiveGeneration(work.GenerationID) {
		retired, err := settle.Retire(ctx, activation.ProducerObsolete)
		if err != nil {
			return nil, "", err
		}
		return map[string]int{}, retired.Outcome, nil
	}
	if !plan.carries {
		retired, err := settle.Retire(ctx, activation.ProducerInapplicable)
		if err != nil {
			return nil, "", err
		}
		return map[string]int{}, retired.Outcome, nil
	}
	counts := make(map[string]int)
	queue := reducerqueue.NewReducerQueue(settle.Tx(), "", 0)
	queue.Now = s.Now
	for _, group := range plan.groups {
		var reopenedDriftIDs []string
		for _, id := range group.candidateIDs {
			reopened, err := queue.ReopenSucceeded(ctx, id, telemetry.RequeueReasonProducerActivationSettle)
			if err != nil {
				return nil, "", fmt.Errorf("reopen %s producer dependents: %w", group.domain, err)
			}
			// Count transitions, not listings: an item a concurrent
			// epoch pass already reopened must not count here.
			if reopened {
				if group.domain == reducercontract.DomainAWSCloudRuntimeDrift {
					reopenedDriftIDs = append(reopenedDriftIDs, id)
				}
				counts[string(group.domain)]++
			}
		}
		// Hoist fingerprint deletes strictly after all drift fact_work_items
		// updates complete, in ascending work_item_id order (L1), and only for
		// rows this settle actually transitioned.
		for _, id := range reopenedDriftIDs {
			if _, err := settle.Tx().ExecContext(ctx, pgactivation.DeleteAWSDriftReopenFingerprintQuery, id); err != nil {
				return nil, "", fmt.Errorf("clear aws drift reopen fingerprint for %s: %w", id, err)
			}
		}
	}
	owned, err := settle.StillOwned(ctx)
	if err != nil {
		return nil, "", err
	}
	if !owned {
		return nil, "", fmt.Errorf("settle claimed producer activation: reopen: %w", ErrProducerLeaseLost)
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	completed, err := settle.Complete(ctx, total)
	if err != nil {
		return nil, "", err
	}
	return committedSettleCounts(counts, completed.Outcome), completed.Outcome, nil
}

// committedSettleCounts reports the reopen counts for a closed settle. Only
// a completed settle committed its reopen; any other outcome rolled back,
// so it reports empty counts and the retry counts the rows.
func committedSettleCounts(counts map[string]int, outcome activation.ProducerOutcome) map[string]int {
	if outcome != activation.ProducerCompleted {
		return map[string]int{}
	}
	return counts
}

// listProducerDependentItemIDs runs one dependency-index listing for the owed
// producer generation. args holds the listing's parameters after the domain:
// the owed-at bound then the owed key arrays.
func listProducerDependentItemIDs(ctx context.Context, queryer db.Queryer, query, domain string, args ...any) ([]string, error) {
	params := append([]any{domain}, args...)
	rows, err := queryer.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, fmt.Errorf("list producer dependent %s items: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list producer dependent %s items: scan: %w", domain, err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list producer dependent %s items: %w", domain, err)
	}
	return ids, nil
}

// sortedUniqueWorkItemIDs sorts ids in ascending byte order (matching Postgres
// COLLATE "C") and removes duplicates so lock acquisition follows rule L1.
func sortedUniqueWorkItemIDs(ids []string) []string {
	if len(ids) <= 1 {
		return ids
	}
	sort.Strings(ids)
	unique := ids[:1]
	for _, id := range ids[1:] {
		if id != unique[len(unique)-1] {
			unique = append(unique, id)
		}
	}
	return unique
}
