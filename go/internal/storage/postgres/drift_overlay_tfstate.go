// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// Closed read labels for TerraformDriftReadDeltaUnion, one per overlay
// entry point below.
const (
	terraformDriftReadCanonical    = "canonical"
	terraformDriftReadBackendFacts = "backend_facts"
	terraformDriftReadConfig       = "config"
	terraformDriftReadSubject      = "terraform drift read"
	terraformDriftReadSpanEvent    = "terraform_drift_read.delta_union"
)

// TerraformDriftOverlay groups the delta-aware Terraform drift readers
// (issue #10006). The tfstate package holds the static query texts and
// pure decode helpers but cannot run the overlay itself: this package
// imports tfstate, so an import back would be a cycle. Construct one per
// wiring site from the site's FactStore and wire the value itself into
// the resolver, discovery, and evidence-loader ports: it satisfies
// tfstatebackend.TerraformBackendQuery and
// terraformstate.BackendFactReader, and its LoadDriftConfig feeds the
// evidence loader's OverlaidConfig seam. A nil Store fails every entry
// closed.
type TerraformDriftOverlay struct {
	Store *FactStore
	// Caller is the closed TerraformBackendCaller* service label (#10102);
	// unset or unknown values normalize to unknown at emission time.
	Caller string
}

// Port assertions: the overlay value plugs into production wiring
// wherever the active-only readers sit today.
var (
	_ tfstatebackend.TerraformBackendQuery      = TerraformDriftOverlay{}
	_ tfstatebackend.BatchTerraformBackendQuery = TerraformDriftOverlay{}
	_ tfstatebackend.StateKeyBackendQuery       = TerraformDriftOverlay{}
	_ terraformstate.BackendFactReader          = TerraformDriftOverlay{}
)

// sink names where one entry point records its overlay decisions.
func (o TerraformDriftOverlay) sink(read string) deltaOverlayTelemetry {
	sink := deltaOverlayTelemetry{
		read:      read,
		subject:   terraformDriftReadSubject,
		spanEvent: terraformDriftReadSpanEvent,
	}
	if o.Store != nil {
		if inst := o.Store.Instruments(); inst != nil {
			sink.counter = inst.TerraformDriftReadDeltaUnion
		}
	}
	return sink
}

// driftOverlayRow is one overlay-mergeable row from a tfstate overlay
// query text: the payload the reader decodes plus the row identity the
// shared overlay merge keys on. Per-text scan functions fill the fields
// their text selects; unused fields stay zero.
type driftOverlayRow struct {
	factID        string
	scopeID       string
	generationID  string
	stableKey     string
	relativePath  string
	observedAt    time.Time
	repoID        string
	repoLocalPath string
	// payload carries the decoded-array column (terraform_resources or
	// terraform_modules); contextPayload carries the backend-context
	// object column (canonical and backend-facts texts).
	payload        []byte
	contextPayload []byte
}

// overlayEnvelope projects a row to the partial envelope the shared
// merge keys on: file-kind attribution by payload relative_path plus
// stable-key replacement. Tombstones never reach here (every overlay
// text filters them); the delta's own tombstones arrive through the
// overlay inputs read and remove base rows by key there.
func overlayEnvelope(row driftOverlayRow) facts.Envelope {
	return facts.Envelope{
		FactID:        row.factID,
		ScopeID:       row.scopeID,
		GenerationID:  row.generationID,
		FactKind:      "file",
		StableFactKey: row.stableKey,
		ObservedAt:    row.observedAt,
		Payload:       map[string]any{"relative_path": row.relativePath},
	}
}

// overlaidRowsOnSnapshot runs one active/base leg pair on an already-open
// snapshot. Callers that read several legs under one atomic view (anchor
// plus module plus config, or the discovery legs) share the snapshot — and
// its cached targets lookup — instead of opening a snapshot per leg.
func (o TerraformDriftOverlay) overlaidRowsOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	sink deltaOverlayTelemetry,
	activeQuery string,
	baseQuery string,
	activeArgs []any,
	scan func(db.Rows) (driftOverlayRow, error),
) (merged, active []driftOverlayRow, targets []deltaOverlayTarget, err error) {
	reader := snapshot.store
	active, err = queryDriftOverlayRows(ctx, reader.database, activeQuery, activeArgs, scan)
	if err != nil {
		return nil, nil, nil, err
	}
	targets, err = snapshot.deltaTargets(ctx)
	if err != nil {
		reader.recordDeltaOverlayFailure(ctx, sink)
		return nil, nil, nil, err
	}
	var base []driftOverlayRow
	if baseGenerations, runBase := deltaOverlayBaseGenerations(targets); runBase {
		baseArgs := append(append([]any{}, activeArgs...), baseGenerations)
		base, err = queryDriftOverlayRows(ctx, reader.database, baseQuery, baseArgs, scan)
		if err != nil {
			reader.recordDeltaOverlayFailure(ctx, sink)
			return nil, nil, nil, err
		}
	}
	merged, err = mergeDriftOverlayRows(ctx, reader, sink, targets, active, base)
	if err != nil {
		return nil, nil, nil, err
	}
	return merged, active, targets, nil
}

// queryDriftOverlayRows runs one overlay query text and scans every row.
func queryDriftOverlayRows(
	ctx context.Context,
	database db.Queryer,
	query string,
	args []any,
	scan func(db.Rows) (driftOverlayRow, error),
) ([]driftOverlayRow, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list terraform drift overlay rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []driftOverlayRow
	for rows.Next() {
		row, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("scan terraform drift overlay row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terraform drift overlay rows: %w", err)
	}
	return out, nil
}

// mergeDriftOverlayRows overlays base rows under active rows through the
// shared overlayDeltaBase and maps the surviving envelopes back to rows
// by fact id. Every survivor originates from the active or base page,
// so the lookup is total.
func mergeDriftOverlayRows(
	ctx context.Context,
	reader FactStore,
	sink deltaOverlayTelemetry,
	targets []deltaOverlayTarget,
	active, base []driftOverlayRow,
) ([]driftOverlayRow, error) {
	toEnvelopes := func(rows []driftOverlayRow) []facts.Envelope {
		env := make([]facts.Envelope, 0, len(rows))
		for _, row := range rows {
			env = append(env, overlayEnvelope(row))
		}
		return env
	}
	merged, err := reader.overlayDeltaBase(ctx, sink, targets, toEnvelopes(active), toEnvelopes(base))
	if err != nil {
		return nil, err
	}
	byID := make(map[string]driftOverlayRow, len(active)+len(base))
	for _, row := range active {
		byID[row.factID] = row
	}
	for _, row := range base {
		byID[row.factID] = row
	}
	out := make([]driftOverlayRow, 0, len(merged))
	for _, env := range merged {
		row, ok := byID[env.FactID]
		if !ok {
			return nil, fmt.Errorf("overlay merged unknown fact id %q", env.FactID)
		}
		out = append(out, row)
	}
	return out, nil
}

// ListTerraformBackendsByLocator answers
// tfstatebackend.TerraformBackendQuery over the delta overlay:
// base-full backend files merge under their scope's active generation,
// so one (repo, scope) group survives per live owner with CommitID at
// the active generation. It satisfies the resolver's query port; wire
// the overlay value itself wherever the active-only
// tfstate.PostgresTerraformBackendQuery is constructed today. Blank
// inputs are rejected exactly like the active-only method.
func (o TerraformDriftOverlay) ListTerraformBackendsByLocator(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) ([]tfstatebackend.TerraformBackendRow, error) {
	backendKind = strings.TrimSpace(backendKind)
	if backendKind == "" {
		return nil, fmt.Errorf("backend kind must not be blank")
	}
	locatorHash = strings.TrimSpace(locatorHash)
	if locatorHash == "" {
		return nil, fmt.Errorf("locator hash must not be blank")
	}
	key := tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash}
	grouped, err := o.ListTerraformBackendsByLocators(ctx, []tfstatebackend.BackendLocatorKey{key})
	if err != nil {
		return nil, err
	}
	return grouped[key], nil
}

// ListTerraformBackendsByLocators reads the canonical backend rows + delta overlay
// once in a single RepeatableRead snapshot and groups matches by all requested keys.
func (o TerraformDriftOverlay) ListTerraformBackendsByLocators(
	ctx context.Context,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("terraform drift overlay store is required")
	}
	keySet, err := tfstate.NormalizeBackendLocatorKeySet(keys)
	if err != nil {
		return nil, err
	}
	if len(keySet) == 0 {
		return map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{}, nil
	}
	var out map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow
	err = o.Store.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		var snapErr error
		out, snapErr = o.listTerraformBackendsByLocatorSetOnSnapshot(ctx, snapshot, keySet)
		return snapErr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (o TerraformDriftOverlay) listTerraformBackendsByLocatorsOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	if o.Store == nil {
		return nil, fmt.Errorf("terraform drift overlay store is required")
	}
	keySet, err := tfstate.NormalizeBackendLocatorKeySet(keys)
	if err != nil {
		return nil, err
	}
	if len(keySet) == 0 {
		return map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow{}, nil
	}
	return o.listTerraformBackendsByLocatorSetOnSnapshot(ctx, snapshot, keySet)
}

func (o TerraformDriftOverlay) listTerraformBackendsByLocatorSetOnSnapshot(
	ctx context.Context,
	snapshot *deltaOverlaySnapshot,
	keySet map[tfstatebackend.BackendLocatorKey]struct{},
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	baseQuery, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveTerraformBackendCanonicalQuery, 1)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	ctx = db.WithQuerySummary(ctx, tfstate.TerraformBackendReadCanonical)
	sink := o.sink(terraformDriftReadCanonical)
	rows, _, targets, err := o.overlaidRowsOnSnapshot(
		ctx, snapshot, sink, tfstate.ActiveTerraformBackendCanonicalQuery, baseQuery, nil, scanDriftCanonicalRow,
	)
	if err != nil {
		tfstate.RecordBackendRead(ctx, o.Store.Instruments(), tfstate.TerraformBackendReadCanonical, o.Caller, start, true)
		return nil, err
	}
	out, err := matchDriftCanonicalRowsByKeys(rows, targets, keySet)
	if err != nil {
		tfstate.RecordBackendRead(ctx, o.Store.Instruments(), tfstate.TerraformBackendReadCanonical, o.Caller, start, true)
		return nil, err
	}
	tfstate.RecordBackendRead(ctx, o.Store.Instruments(), tfstate.TerraformBackendReadCanonical, o.Caller, start, false)
	return out, nil
}

// scanDriftCanonicalRow scans ActiveTerraformBackendCanonicalQuery's ten columns.
func scanDriftCanonicalRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.repoID, &row.scopeID, &row.generationID, &row.observedAt,
		&row.repoLocalPath, &row.contextPayload,
		&row.factID, &row.stableKey, &tombstone, &row.relativePath,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}

// scanDriftPayloadRow scans config/module overlay rows (8 columns).
func scanDriftPayloadRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.factID, &row.scopeID, &row.generationID, &row.stableKey,
		&tombstone, &row.relativePath, &row.payload, &row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}

// scanDriftFactsRow scans backend-facts overlay rows (9 columns).
func scanDriftFactsRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.repoID, &row.contextPayload,
		&row.factID, &row.scopeID, &row.generationID, &row.stableKey,
		&tombstone, &row.relativePath, &row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}

// scanDriftTerragruntRow scans Terragrunt overlay rows (10 columns).
func scanDriftTerragruntRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.repoID, &row.repoLocalPath, &row.payload,
		&row.factID, &row.scopeID, &row.generationID, &row.stableKey,
		&tombstone, &row.relativePath, &row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}

// scanDriftLocalCandidateRow scans local-candidate overlay rows (9 columns).
func scanDriftLocalCandidateRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.repoID, &row.relativePath, &row.repoLocalPath,
		&row.factID, &row.scopeID, &row.generationID, &row.stableKey,
		&tombstone, &row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
}

// driftFactsCandidates decodes surviving fact rows into discovery candidates,
// merging each repo's file contexts first in deterministic sorted-repo order.
func driftFactsCandidates(rows []driftOverlayRow) ([]terraformstate.DiscoveryCandidate, error) {
	contexts := map[string]tfstate.TerraformBackendFactContext{}
	for _, row := range rows {
		repoID := strings.TrimSpace(row.repoID)
		if repoID == "" {
			continue
		}
		contextValue, err := tfstate.DecodeTerraformBackendFactContext(row.contextPayload)
		if err != nil {
			return nil, err
		}
		contexts[repoID] = tfstate.MergeTerraformBackendFactContext(contexts[repoID], contextValue)
	}
	repos := make([]string, 0, len(contexts))
	for repoID := range contexts {
		repos = append(repos, repoID)
	}
	sort.Strings(repos)
	var candidates []terraformstate.DiscoveryCandidate
	for _, repoID := range repos {
		candidates = append(candidates, tfstate.TerraformBackendCandidatesFromContext(repoID, "", contexts[repoID])...)
	}
	return candidates, nil
}

// driftTerragruntCandidates decodes surviving Terragrunt remote_state rows
// into discovery candidates through the shared tfstate decoder.
func driftTerragruntCandidates(rows []driftOverlayRow) ([]terraformstate.DiscoveryCandidate, error) {
	var candidates []terraformstate.DiscoveryCandidate
	for _, row := range rows {
		decoded, err := tfstate.DecodeTerragruntRemoteStateCandidates(row.repoID, row.repoLocalPath, row.payload)
		if err != nil {
			return nil, fmt.Errorf("list terragrunt remote_state facts: %w", err)
		}
		candidates = append(candidates, decoded...)
	}
	return candidates, nil
}

// driftLocalCandidates projects surviving repo-local state candidate rows
// against the configured approval set, deduplicating into seen.
func driftLocalCandidates(
	rows []driftOverlayRow,
	approved tfstate.LocalStateCandidateApprovalSet,
	seen map[string]struct{},
) []terraformstate.DiscoveryCandidate {
	var candidates []terraformstate.DiscoveryCandidate
	for _, row := range rows {
		candidate, ok := approved.Build(row.repoID, row.relativePath, row.repoLocalPath)
		if !ok {
			continue
		}
		key := candidate.State.Locator + "\x00" + candidate.State.VersionID
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, candidate)
	}
	return candidates
}

type discoveryOverlayBaseQueries struct {
	backendFacts    string
	terragrunt      string
	localCandidates string
	filteredBackend string
	filteredTG      string
}

func deriveDiscoveryOverlayBaseQueries() (discoveryOverlayBaseQueries, error) {
	var out discoveryOverlayBaseQueries
	for _, pair := range []struct {
		active string
		dest   *string
	}{
		{tfstate.ActiveTerraformBackendFactsQuery, &out.backendFacts},
		{tfstate.ActiveTerragruntRemoteStateFactsQuery, &out.terragrunt},
		{tfstate.ActiveTerraformStateLocalCandidateFactsQuery, &out.localCandidates},
		{tfstate.ActiveTerraformBackendFactsByFilterQuery, &out.filteredBackend},
		{tfstate.ActiveTerragruntRemoteStateFactsByFilterQuery, &out.filteredTG},
	} {
		var err error
		if *pair.dest, err = deriveDeltaOverlayBaseQuery(pair.active, 2); err != nil {
			return discoveryOverlayBaseQueries{}, err
		}
	}
	return out, nil
}

// matchDriftCanonicalRowsByKeys converts the live (repo, scope) groups
// (groupDriftCanonicalRows) into canonical backend rows matching any
// requested composite key.
func matchDriftCanonicalRowsByKeys(
	rows []driftOverlayRow,
	targets []deltaOverlayTarget,
	keySet map[tfstatebackend.BackendLocatorKey]struct{},
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	groups, err := groupDriftCanonicalRows(rows, targets)
	if err != nil {
		return nil, err
	}
	out := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, len(keySet))
	for _, group := range groups {
		candidates := tfstate.TerraformBackendCandidatesFromContext(group.repoID, group.repoLocalPath, group.context)
		tfstate.AppendMatchingBackendRowsByKeysFromCandidates(
			out, group.repoID, group.scopeID, group.commitID, group.observedAt, candidates, keySet,
		)
	}
	return out, nil
}
