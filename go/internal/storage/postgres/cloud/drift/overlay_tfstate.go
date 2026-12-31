// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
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
// pure decode helpers, while this package runs them over facts/overlay.
// Construct one per wiring site with the site's database handle and optional
// telemetry instruments/logger and wire the value itself into the resolver,
// discovery, and evidence-loader ports: it satisfies
// tfstatebackend.TerraformBackendQuery and
// coretfstate.BackendFactReader, and its LoadDriftConfig feeds the
// evidence loader's OverlaidConfig seam. A nil DB fails every entry closed.
type TerraformDriftOverlay struct {
	// DB is the Postgres query handle for the overlay read.
	DB db.ExecQueryer
	// Instruments holds optional OpenTelemetry metrics recorded by overlay reads.
	Instruments *telemetry.Instruments
	// Logger holds an optional structured logger for overlay diagnostics.
	Logger *slog.Logger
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
	_ coretfstate.BackendFactReader             = TerraformDriftOverlay{}
)

func (o TerraformDriftOverlay) overlayEnv() factoverlay.Env {
	return factoverlay.Env{
		DB:          o.DB,
		Instruments: o.Instruments,
		Logger:      o.Logger,
	}
}

// sink names where one entry point records its overlay decisions.
func (o TerraformDriftOverlay) sink(read string) factoverlay.Telemetry {
	sink := factoverlay.Telemetry{
		Read:      read,
		Subject:   terraformDriftReadSubject,
		SpanEvent: terraformDriftReadSpanEvent,
	}
	if o.Instruments != nil {
		sink.Counter = o.Instruments.TerraformDriftReadDeltaUnion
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
	factKind      string
	stableKey     string
	relativePath  string
	observedAt    time.Time
	repoID        string
	repoLocalPath string
	content       string
	// payload carries the decoded-array column (terraform_resources,
	// terraform_modules, or terragrunt_inputs); contextPayload carries the
	// backend-context object column (canonical and backend-facts texts).
	payload        []byte
	contextPayload []byte
}

// overlayEnvelope projects a row to the partial envelope the shared
// merge keys on: file-kind attribution by payload relative_path (or
// content_path for content facts) plus stable-key replacement.
func overlayEnvelope(row driftOverlayRow) facts.Envelope {
	kind := strings.TrimSpace(row.factKind)
	if kind == "" {
		kind = "file"
	}
	pathKey := "relative_path"
	if kind == "content" {
		pathKey = "content_path"
	}
	return facts.Envelope{
		FactID:        row.factID,
		ScopeID:       row.scopeID,
		GenerationID:  row.generationID,
		FactKind:      kind,
		StableFactKey: row.stableKey,
		ObservedAt:    row.observedAt,
		Payload:       map[string]any{pathKey: row.relativePath},
	}
}

// overlaidRowsOnSnapshot runs one active/base leg pair on an already-open
// snapshot. Callers that read several legs under one atomic view (anchor
// plus module plus config, or the discovery legs) share the snapshot — and
// its cached targets lookup — instead of opening a snapshot per leg.
func (o TerraformDriftOverlay) overlaidRowsOnSnapshot(
	ctx context.Context,
	snapshot *factoverlay.Snapshot,
	sink factoverlay.Telemetry,
	activeQuery string,
	baseQuery string,
	activeArgs []any,
	scan func(db.Rows) (driftOverlayRow, error),
) (merged, active []driftOverlayRow, targets []factoverlay.Target, err error) {
	env := snapshot.Env()
	active, err = queryDriftOverlayRows(ctx, env.DB, activeQuery, activeArgs, scan)
	if err != nil {
		return nil, nil, nil, err
	}
	targets, err = snapshot.DeltaTargets(ctx)
	if err != nil {
		factoverlay.RecordFailure(ctx, sink)
		return nil, nil, nil, err
	}
	var base []driftOverlayRow
	if baseGenerations, runBase := factoverlay.BaseGenerations(targets); runBase {
		baseArgs := append(append([]any{}, activeArgs...), baseGenerations)
		base, err = queryDriftOverlayRows(ctx, env.DB, baseQuery, baseArgs, scan)
		if err != nil {
			factoverlay.RecordFailure(ctx, sink)
			return nil, nil, nil, err
		}
	}
	merged, err = mergeDriftOverlayRows(ctx, env, sink, targets, active, base)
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
// shared factoverlay.Base and maps the surviving envelopes back to rows
// by fact id. Every survivor originates from the active or base page,
// so the lookup is total.
func mergeDriftOverlayRows(
	ctx context.Context,
	env factoverlay.Env,
	sink factoverlay.Telemetry,
	targets []factoverlay.Target,
	active, base []driftOverlayRow,
) ([]driftOverlayRow, error) {
	toEnvelopes := func(rows []driftOverlayRow) []facts.Envelope {
		env := make([]facts.Envelope, 0, len(rows))
		for _, row := range rows {
			env = append(env, overlayEnvelope(row))
		}
		return env
	}
	merged, err := factoverlay.Base(ctx, env, sink, targets, toEnvelopes(active), toEnvelopes(base))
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
	if o.DB == nil {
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
	err = factoverlay.WithSnapshot(ctx, o.overlayEnv(), func(snapshot *factoverlay.Snapshot) error {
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
	snapshot *factoverlay.Snapshot,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	if o.DB == nil {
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
	snapshot *factoverlay.Snapshot,
	keySet map[tfstatebackend.BackendLocatorKey]struct{},
) (map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, error) {
	start := time.Now()
	ctx = db.WithQuerySummary(ctx, tfstate.TerraformBackendReadCanonical)
	groups, err := o.loadDriftCanonicalGroupsOnSnapshot(ctx, snapshot, true)
	if err != nil {
		tfstate.RecordBackendRead(ctx, o.Instruments, tfstate.TerraformBackendReadCanonical, o.Caller, start, true)
		return nil, err
	}
	out := make(map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow, len(keySet))
	for _, group := range groups {
		candidates := tfstate.TerraformBackendCandidatesFromContext(group.repoID, group.repoLocalPath, group.context)
		tfstate.AppendMatchingBackendRowsByKeysFromCandidates(
			out, group.repoID, group.scopeID, group.commitID, group.observedAt, candidates, keySet,
		)
	}
	tfstate.RecordBackendRead(ctx, o.Instruments, tfstate.TerraformBackendReadCanonical, o.Caller, start, false)
	return out, nil
}

// scanDriftVarInputRow scans ActiveBackendVarInputFilesForOverlayQuery's 11 columns.
func scanDriftVarInputRow(rows db.Rows) (driftOverlayRow, error) {
	var row driftOverlayRow
	var tombstone bool
	if err := rows.Scan(
		&row.factID, &row.scopeID, &row.generationID, &row.factKind,
		&row.stableKey, &tombstone, &row.relativePath, &row.repoID,
		&row.content, &row.payload, &row.observedAt,
	); err != nil {
		return driftOverlayRow{}, err
	}
	return row, nil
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
func driftFactsCandidates(rows []driftOverlayRow) ([]coretfstate.DiscoveryCandidate, error) {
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
	var candidates []coretfstate.DiscoveryCandidate
	for _, repoID := range repos {
		candidates = append(candidates, tfstate.TerraformBackendCandidatesFromContext(repoID, "", contexts[repoID])...)
	}
	return candidates, nil
}

// driftTerragruntCandidates decodes surviving Terragrunt remote_state rows
// into discovery candidates through the shared tfstate decoder.
func driftTerragruntCandidates(rows []driftOverlayRow) ([]coretfstate.DiscoveryCandidate, error) {
	var candidates []coretfstate.DiscoveryCandidate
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
) []coretfstate.DiscoveryCandidate {
	var candidates []coretfstate.DiscoveryCandidate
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
		if *pair.dest, err = factoverlay.DeriveBaseQuery(pair.active, 2); err != nil {
			return discoveryOverlayBaseQueries{}, err
		}
	}
	return out, nil
}
