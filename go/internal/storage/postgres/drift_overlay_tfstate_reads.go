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

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// TerraformStateCandidates answers coretfstate.BackendFactReader over the
// delta overlay: the backend-facts, Terragrunt remote_state, local-candidate,
// and filtered discovery legs all share one read-only repeatable-read snapshot
// (and its single delta-target lookup) and merge base-full files back in
// through the shared overlay helper (#10006, #10101). When no scope is
// delta-active, zero base scans run.
func (o TerraformDriftOverlay) TerraformStateCandidates(
	ctx context.Context,
	query coretfstate.DiscoveryQuery,
) ([]coretfstate.DiscoveryCandidate, error) {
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
	var candidates []coretfstate.DiscoveryCandidate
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
	backendFilters []coretfstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]coretfstate.DiscoveryCandidate, error) {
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
	backendFilters []coretfstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]coretfstate.DiscoveryCandidate, error) {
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
	backendFilters []coretfstate.DiscoveryBackendFilter,
	seen map[string]struct{},
) ([]coretfstate.DiscoveryCandidate, error) {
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

// checkDriftConfigAnchorOn fails closed when generationID is not the scope's active generation.
func checkDriftConfigAnchorOn(ctx context.Context, database db.Queryer, scopeID, generationID string) error {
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

// LoadDriftConfig loads one scope's current config over the delta overlay
// under a single repeatable-read snapshot, failing closed if generationID
// does not match the scope's active generation.
func (o TerraformDriftOverlay) LoadDriftConfig(ctx context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
	if o.Store == nil {
		return tfstate.OverlaidConfig{}, fmt.Errorf("terraform drift overlay store is required")
	}
	moduleBase, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveModuleCallsForOverlayQuery, 2)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	configBase, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveConfigResourcesForOverlayQuery, 2)
	if err != nil {
		return tfstate.OverlaidConfig{}, err
	}
	sink := o.sink(terraformDriftReadConfig)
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

type driftCanonicalGroup struct {
	repoID        string
	scopeID       string
	commitID      string
	observedAt    time.Time
	repoLocalPath string
	context       tfstate.TerraformBackendFactContext
}

// groupDriftCanonicalRows folds surviving overlay rows into one live (repo, scope)
// context anchored at the scope's active generation.
func groupDriftCanonicalRows(rows []driftOverlayRow, targets []deltaOverlayTarget) ([]*driftCanonicalGroup, error) {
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
		repoID, scopeID := strings.TrimSpace(row.repoID), strings.TrimSpace(row.scopeID)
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
			group = &driftCanonicalGroup{repoID: repoID, scopeID: scopeID, commitID: commitID, observedAt: row.observedAt.UTC()}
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
		if row.repoLocalPath != "" && (row.generationID == group.commitID || group.repoLocalPath == "") {
			group.repoLocalPath = row.repoLocalPath
		}
	}
	return order, nil
}

func (o TerraformDriftOverlay) loadDriftCanonicalGroupsOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	requireFullCandidate bool,
) ([]*driftCanonicalGroup, error) {
	baseQuery, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveTerraformBackendCanonicalQuery, 1)
	if err != nil {
		return nil, err
	}
	rows, _, targets, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, o.sink(terraformDriftReadCanonical),
		tfstate.ActiveTerraformBackendCanonicalQuery, baseQuery, nil, scanDriftCanonicalRow,
	)
	if err != nil {
		return nil, err
	}
	groups, err := groupDriftCanonicalRows(rows, targets)
	if err != nil {
		return nil, err
	}
	if err := o.enrichDriftGroupsVarInputsOnSnapshot(ctx, snapshot, groups, requireFullCandidate); err != nil {
		return nil, err
	}
	return groups, nil
}

func (o TerraformDriftOverlay) enrichDriftGroupsVarInputsOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	groups []*driftCanonicalGroup,
	requireFullCandidate bool,
) error {
	byScope := make(map[string][]*driftCanonicalGroup)
	for _, g := range groups {
		if tfstate.ContextNeedsBackendVarInputs(g.repoID, g.repoLocalPath, g.context, requireFullCandidate) {
			byScope[g.scopeID] = append(byScope[g.scopeID], g)
		}
	}
	if len(byScope) == 0 {
		return nil
	}
	scopeIDs := make([]string, 0, len(byScope))
	for sc := range byScope {
		scopeIDs = append(scopeIDs, sc)
	}
	sort.Strings(scopeIDs)
	baseQuery, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveBackendVarInputFilesForOverlayQuery, 2)
	if err != nil {
		return err
	}
	varRows, _, _, err := o.overlaidRowsOnSnapshot(
		db.WithQuerySummary(ctx, "terraform_backend_var_inputs"),
		snapshot, o.sink(terraformDriftReadCanonical),
		tfstate.ActiveBackendVarInputFilesForOverlayQuery, baseQuery, []any{scopeIDs}, scanDriftVarInputRow,
	)
	if err != nil {
		return err
	}
	for _, row := range varRows {
		repoID := strings.TrimSpace(row.repoID)
		for _, g := range byScope[strings.TrimSpace(row.scopeID)] {
			if repoID == "" || g.repoID == "" || repoID == g.repoID {
				tfstate.AppendBackendVarInputToContext(&g.context, row.relativePath, row.content, row.payload)
			}
		}
	}
	return nil
}

// ListTerraformBackendsByStateKeys answers tfstatebackend.StateKeyBackendQuery
// over the delta-overlaid canonical backend and *.tfvars/Terragrunt input reads.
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
	start := time.Now()
	readCtx := db.WithQuerySummary(ctx, tfstate.TerraformBackendReadCanonical)
	err := o.Store.withDeltaOverlaySnapshot(readCtx, func(snapshot *deltaOverlaySnapshot) error {
		groups, snapErr := o.loadDriftCanonicalGroupsOnSnapshot(readCtx, snapshot, false)
		if snapErr != nil {
			return snapErr
		}
		for _, group := range groups {
			tfstate.AppendStateKeyOwnersFromContext(
				out, group.repoID, group.scopeID, group.commitID, group.observedAt,
				group.repoLocalPath, group.context, keySet,
			)
		}
		return nil
	})
	tfstate.RecordBackendRead(readCtx, o.Store.Instruments(), tfstate.TerraformBackendReadCanonical, o.Caller, start, err != nil)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stateKeyOwnersFromDriftRows groups overlay rows into live (repo, scope)
// contexts and appends StateKeyOwner rows for every requested key.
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
