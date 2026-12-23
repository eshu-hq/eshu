// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TerraformStateCandidates answers terraformstate.BackendFactReader over the
// delta overlay: the backend-facts, Terragrunt remote_state, local-candidate,
// and filtered discovery legs all share one read-only repeatable-read snapshot
// (and its single delta-target lookup) and merge base-full files back in
// through the shared overlay helper (#10006, #10101). When no scope is
// delta-active, zero base scans run.
func (o TerraformDriftOverlay) TerraformStateCandidates(
	ctx context.Context,
	query terraformstate.DiscoveryQuery,
) ([]terraformstate.DiscoveryCandidate, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("terraform drift overlay store is required")
	}
	repoIDs := filters.CleanFactKinds(query.RepoIDs)
	backendFilters := tfstate.CleanTerraformStateBackendFilters(query.BackendFilters)
	if len(repoIDs) == 0 && len(backendFilters) == 0 {
		return nil, nil
	}
	var approved tfstate.LocalStateCandidateApprovalSet
	if query.IncludeLocalStateCandidates && len(repoIDs) > 0 {
		approved = tfstate.NewLocalStateCandidateApprovalSet(query.ApprovedLocalCandidates)
	}
	baseQueries, err := deriveDiscoveryOverlayBaseQueries()
	if err != nil {
		return nil, err
	}
	sink := o.sink(terraformDriftReadBackendFacts)
	var candidates []terraformstate.DiscoveryCandidate
	err = o.Store.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		seen := map[string]struct{}{}
		if len(repoIDs) > 0 {
			var snapErr error
			candidates, snapErr = o.repoDiscoveryCandidatesOnSnapshot(
				ctx, snapshot, sink, baseQueries, repoIDs, approved, backendFilters, seen,
			)
			if snapErr != nil {
				return snapErr
			}
		}
		if len(backendFilters) > 0 {
			filtered, snapErr := o.filteredDiscoveryCandidatesOnSnapshot(
				ctx, snapshot, sink, baseQueries, backendFilters, seen,
			)
			if snapErr != nil {
				return snapErr
			}
			candidates = append(candidates, filtered...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return candidates, nil
}

func (o TerraformDriftOverlay) repoDiscoveryCandidatesOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	sink deltaOverlayTelemetry,
	baseQueries discoveryOverlayBaseQueries,
	repoIDs []string,
	approved tfstate.LocalStateCandidateApprovalSet,
	backendFilters []terraformstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]terraformstate.DiscoveryCandidate, error) {
	args := []any{repoIDs}
	rows, _, _, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, sink, tfstate.ActiveTerraformBackendFactsQuery, baseQueries.backendFacts, args, scanDriftFactsRow,
	)
	if err != nil {
		return nil, err
	}
	rowCandidates, err := driftFactsCandidates(rows)
	if err != nil {
		return nil, err
	}
	candidates := tfstate.AppendTerraformStateCandidatesWithFilterEnrichment(nil, seen, rowCandidates, backendFilters)

	tgRows, _, _, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, sink, tfstate.ActiveTerragruntRemoteStateFactsQuery, baseQueries.terragrunt, args, scanDriftTerragruntRow,
	)
	if err != nil {
		return nil, err
	}
	tgCandidates, err := driftTerragruntCandidates(tgRows)
	if err != nil {
		return nil, err
	}
	candidates = tfstate.AppendTerraformStateCandidatesWithFilterEnrichment(candidates, seen, tgCandidates, backendFilters)

	if approved.Len() > 0 {
		localRows, _, _, err := o.overlaidRowsOnSnapshot(
			ctx, snapshot, sink, tfstate.ActiveTerraformStateLocalCandidateFactsQuery, baseQueries.localCandidates, args, scanDriftLocalCandidateRow,
		)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, driftLocalCandidates(localRows, approved, seen)...)
	}
	return candidates, nil
}

func (o TerraformDriftOverlay) filteredDiscoveryCandidatesOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	sink deltaOverlayTelemetry,
	baseQueries discoveryOverlayBaseQueries,
	backendFilters []terraformstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]terraformstate.DiscoveryCandidate, error) {
	filterJSON, err := tfstate.TerraformStateBackendFiltersJSON(backendFilters)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	readCtx := db.WithQuerySummary(ctx, tfstate.TerraformBackendReadFiltered)
	candidates, err := o.queryFilteredDiscoveryCandidates(readCtx, snapshot, sink, baseQueries, filterJSON, backendFilters, seen)
	tfstate.RecordBackendRead(readCtx, o.Store.Instruments(), tfstate.TerraformBackendReadFiltered, o.Caller, start, err != nil)
	return candidates, err
}

func (o TerraformDriftOverlay) queryFilteredDiscoveryCandidates(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	sink deltaOverlayTelemetry,
	baseQueries discoveryOverlayBaseQueries,
	filterJSON string,
	backendFilters []terraformstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]terraformstate.DiscoveryCandidate, error) {
	args := []any{filterJSON}
	rows, _, _, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, sink, tfstate.ActiveTerraformBackendFactsByFilterQuery, baseQueries.filteredBackend, args, scanDriftFactsRow,
	)
	if err != nil {
		return nil, fmt.Errorf("list filtered terraform state backend facts: %w", err)
	}
	rowCandidates, err := driftFactsCandidates(rows)
	if err != nil {
		return nil, fmt.Errorf("list filtered terraform state backend facts: %w", err)
	}
	candidates := tfstate.AppendMatchingTerraformStateCandidates(nil, seen, rowCandidates, backendFilters)

	tgRows, _, _, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, sink, tfstate.ActiveTerragruntRemoteStateFactsByFilterQuery, baseQueries.filteredTG, args, scanDriftTerragruntRow,
	)
	if err != nil {
		return nil, fmt.Errorf("list filtered terragrunt remote_state facts: %w", err)
	}
	tgCandidates, err := driftTerragruntCandidates(tgRows)
	if err != nil {
		return nil, fmt.Errorf("list filtered terragrunt remote_state facts: %w", err)
	}
	return tfstate.AppendMatchingTerraformStateCandidates(candidates, seen, tgCandidates, backendFilters), nil
}

// TerraformDriftOverlayGenerationMismatchFailureClass is the durable
// failure_class for DriftConfigGenerationMismatchError. It labels reducer
// retry, dead-letter, and log signals when a concurrent scope generation
// activation races a repeatable-read drift overlay snapshot (#12942). It is
// deliberately not enrolled in nonCountingReducerRetryFailureClasses so each
// retry consumes a claim attempt and a persistent mismatch still converges
// under the bounded dead-letter policy.
const TerraformDriftOverlayGenerationMismatchFailureClass = "terraform_drift_overlay_generation_mismatch"

// DriftConfigGenerationMismatchError reports that a drift overlay config read
// requested an anchor generation that is not the scope's active generation.
// Because a concurrent generation activation can race the repeatable-read
// overlay snapshot, this error is retryable and self-classifies under
// TerraformDriftOverlayGenerationMismatchFailureClass (#12942).
type DriftConfigGenerationMismatchError struct {
	ScopeID          string
	AnchorGeneration string
	ActiveGeneration string
}

// Error implements error, preserving the existing mismatch message format.
func (e *DriftConfigGenerationMismatchError) Error() string {
	return fmt.Sprintf(
		"terraform drift overlay config generation mismatch: anchor %q is not the scope's active generation %q",
		e.AnchorGeneration, e.ActiveGeneration,
	)
}

// Retryable marks a generation-activation race as retryable on the durable queue.
func (*DriftConfigGenerationMismatchError) Retryable() bool { return true }

// FailureClass names the failure for queue status, metrics, and operator triage.
func (*DriftConfigGenerationMismatchError) FailureClass() string {
	return TerraformDriftOverlayGenerationMismatchFailureClass
}

// checkDriftConfigAnchorOn fails closed when the requested anchor
// generation is not the scope's current active generation. The check
// binds the scope row in ingestion_scopes directly, on every branch:
// the delta-targets lookup only returns is_delta scopes (a targets-only
// guard never fires for a full-active scope) and the config rows can be
// legitimately empty (a row loop over them is vacuous there). An unknown
// scope has no anchor to validate, so it proceeds as before. Callers run
// it on the same snapshot as the legs it guards, so a racing activation
// cannot slip between the check and the reads.
func checkDriftConfigAnchorOn(
	ctx context.Context,
	database db.Queryer,
	scopeID string,
	generationID string,
) error {
	rows, err := database.QueryContext(ctx,
		`SELECT scope.active_generation_id FROM ingestion_scopes AS scope WHERE scope.scope_id = $1`,
		scopeID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return rows.Err()
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !active.Valid || active.String != generationID {
		return &DriftConfigGenerationMismatchError{
			ScopeID:          scopeID,
			AnchorGeneration: generationID,
			ActiveGeneration: active.String,
		}
	}
	return nil
}

// LoadDriftConfig loads one scope's current config over the delta
// overlay: module calls merge first (the prefix maps must see the same
// live tree the resources do), then resources decode against those maps.
// It satisfies the OverlaidConfig seam. The requested generation must
// match the scope's active generation; otherwise the anchor raced
// activation and the read fails closed instead of joining config from
// the wrong generation. Anchor, module, and config legs share one
// read-only repeatable-read snapshot, so all three observe the same
// generation.
func (o TerraformDriftOverlay) LoadDriftConfig(
	ctx context.Context,
	scopeID string,
	generationID string,
) (tfstate.OverlaidConfig, error) {
	if o.Store == nil {
		return tfstate.OverlaidConfig{}, fmt.Errorf("terraform drift overlay store is required")
	}
	// Derive both base texts up front: each binds the same single scope
	// arg plus the candidate base generation ids at placeholder 2.
	moduleBase, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveModuleCallsForOverlayQuery, 2)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	configBase, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveConfigResourcesForOverlayQuery, 2)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	sink := o.sink(terraformDriftReadConfig)
	// One snapshot for the anchor check and both legs: repeatable-read
	// isolation pins all three to the same generation, so a racing
	// activation fails the guard instead of splitting the read.
	var moduleRows, configRows []driftOverlayRow
	err = o.Store.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		if err := checkDriftConfigAnchorOn(ctx, snapshot.store.database, scopeID, generationID); err != nil {
			return err
		}
		var queryErr error
		moduleRows, _, _, queryErr = o.overlaidRowsOnSnapshot(ctx, snapshot, sink, tfstate.ActiveModuleCallsForOverlayQuery, moduleBase, []any{scopeID}, scanDriftPayloadRow)
		if queryErr != nil {
			return queryErr
		}
		configRows, _, _, queryErr = o.overlaidRowsOnSnapshot(ctx, snapshot, sink, tfstate.ActiveConfigResourcesForOverlayQuery, configBase, []any{scopeID}, scanDriftPayloadRow)
		return queryErr
	})
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	recorder := tfstate.PostgresDriftEvidenceLoader{
		Instruments: o.Store.Instruments(),
		Logger:      o.Store.Logger(),
	}.UnresolvedRecorder()
	var modulePayloads [][]byte
	for _, row := range moduleRows {
		modulePayloads = append(modulePayloads, row.payload)
	}
	moduleEntries, err := tfstate.ModuleEntriesFromPayloads(modulePayloads)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	prefixMap, confidenceMap, err := tfstate.ModulePrefixMapFromEntries(ctx, moduleEntries, recorder)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	out := map[string]*tfconfigstate.ResourceRow{}
	for _, row := range configRows {
		entries, err := tfstate.DecodeConfigResourceEntries(row.payload)
		if err != nil {
			return tfstate.OverlaidConfig{}, err
		}
		for _, entry := range entries {
			tfstate.EmitConfigRowsForEntry(entry, prefixMap, confidenceMap, out)
		}
	}
	return tfstate.NewOverlaidConfig(out, prefixMap, confidenceMap).WithModuleEntries(moduleEntries), nil
}

// driftCanonicalGroup is one live (repo, scope) backend context.
type driftCanonicalGroup struct {
	repoID        string
	scopeID       string
	commitID      string
	observedAt    time.Time
	repoLocalPath string
	context       tfstate.TerraformBackendFactContext
}

// groupDriftCanonicalRows groups surviving rows by (repo, scope) at the
// scope's active generation — the delta generation for reached
// delta-active scopes, the rows' own generation otherwise — merges each
// group's backend contexts in deterministic row order, and converts the
// groups matching the composite key. Folding base rows into the active
// group (instead of one group per generation) is what keeps the anchor
// on the live generation: separate base/delta groups for one repo would
// read as ambiguity or anchor the drift join at a superseded commit.
func groupDriftCanonicalRows(
	rows []driftOverlayRow,
	targets []deltaOverlayTarget,
) ([]*driftCanonicalGroup, error) {
	// The live generation per scope: the delta generation for reached
	// delta-active scopes, the rows' own generation otherwise. Base rows
	// surviving the merge belong to a reached scope by construction (an
	// unresolved or refused base keeps delta rows only), so every group
	// anchors at a live commit.
	activeGen := make(map[string]string, len(targets))
	for _, target := range targets {
		activeGen[strings.TrimSpace(target.scopeID)] = strings.TrimSpace(target.generationID)
	}
	ordered := append([]driftOverlayRow{}, rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].repoID != ordered[j].repoID {
			return ordered[i].repoID < ordered[j].repoID
		}
		if ordered[i].scopeID != ordered[j].scopeID {
			return ordered[i].scopeID < ordered[j].scopeID
		}
		if ordered[i].generationID != ordered[j].generationID {
			return ordered[i].generationID < ordered[j].generationID
		}
		if !ordered[i].observedAt.Equal(ordered[j].observedAt) {
			return ordered[i].observedAt.Before(ordered[j].observedAt)
		}
		return ordered[i].factID < ordered[j].factID
	})
	groups := map[string]*driftCanonicalGroup{}
	var order []*driftCanonicalGroup
	for _, row := range ordered {
		// Mirror the active-only reader's input hygiene
		// (tfstate/backend_canonical.go): trim grouping IDs and skip
		// blank keys so corrupt rows cannot form phantom groups.
		repoID := strings.TrimSpace(row.repoID)
		scopeID := strings.TrimSpace(row.scopeID)
		if repoID == "" || scopeID == "" || strings.TrimSpace(row.generationID) == "" {
			continue
		}
		key := repoID + "\x00" + scopeID
		group, seen := groups[key]
		if !seen {
			commitID := strings.TrimSpace(row.generationID)
			if active, ok := activeGen[scopeID]; ok {
				commitID = active
			}
			group = &driftCanonicalGroup{
				repoID:     repoID,
				scopeID:    scopeID,
				commitID:   commitID,
				observedAt: row.observedAt.UTC(),
			}
			groups[key] = group
			order = append(order, group)
		}
		contextValue, err := tfstate.DecodeTerraformBackendFactContext(row.contextPayload)
		if err != nil {
			return nil, err
		}
		group.context = tfstate.MergeTerraformBackendFactContext(group.context, contextValue)
		if row.observedAt.Before(group.observedAt) {
			group.observedAt = row.observedAt.UTC()
		}
		// Prefer the live generation's checkout root: base rows resolve
		// the base repository fact, delta rows the delta's. A group with
		// only base rows (delta touched no backend file) keeps the base
		// path, which still names the live checkout for that file.
		if path := row.repoLocalPath; path != "" {
			if row.generationID == group.commitID || group.repoLocalPath == "" {
				group.repoLocalPath = path
			}
		}
	}
	return order, nil
}

// ListTerraformBackendsByStateKeys answers tfstatebackend.StateKeyBackendQuery
// (the terraform_remote_state unique-key fallback, issue #12701) over the
// same delta-overlaid canonical backend read ListTerraformBackendsByLocators
// runs, so a delta-active scope anchors at its live generation here too.
func (o TerraformDriftOverlay) ListTerraformBackendsByStateKeys(
	ctx context.Context,
	keys []tfstatebackend.BackendStateKey,
) (map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("terraform drift overlay store is required")
	}
	keySet := tfstate.NormalizeStateKeySet(keys)
	out := make(map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner, len(keySet))
	if len(keySet) == 0 {
		return out, nil
	}
	baseQuery, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveTerraformBackendCanonicalQuery, 1)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	readCtx := db.WithQuerySummary(ctx, tfstate.TerraformBackendReadCanonical)
	err = o.Store.withDeltaOverlaySnapshot(readCtx, func(snapshot *deltaOverlaySnapshot) error {
		rows, _, targets, snapErr := o.overlaidRowsOnSnapshot(
			readCtx, snapshot, o.sink(terraformDriftReadCanonical),
			tfstate.ActiveTerraformBackendCanonicalQuery, baseQuery, nil, scanDriftCanonicalRow,
		)
		if snapErr != nil {
			return snapErr
		}
		return stateKeyOwnersFromDriftRows(rows, targets, keySet, out)
	})
	tfstate.RecordBackendRead(readCtx, o.Store.Instruments(), tfstate.TerraformBackendReadCanonical, o.Caller, start, err != nil)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stateKeyOwnersFromDriftRows groups overlay rows into live (repo, scope)
// contexts (groupDriftCanonicalRows) and appends a StateKeyOwner for every
// requested key each context declares, anchored at the live generation.
func stateKeyOwnersFromDriftRows(
	rows []driftOverlayRow,
	targets []deltaOverlayTarget,
	keySet map[tfstatebackend.BackendStateKey]struct{},
	out map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner,
) error {
	groups, err := groupDriftCanonicalRows(rows, targets)
	if err != nil {
		return err
	}
	for _, group := range groups {
		tfstate.AppendStateKeyOwnersFromContext(
			out, group.repoID, group.scopeID, group.commitID, group.observedAt,
			group.repoLocalPath, group.context, keySet,
		)
	}
	return nil
}
