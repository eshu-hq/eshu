// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// Thin exports for the parent-package delta-overlay entry points
// (drift_overlay_tfstate.go, issue #10006). The parent package imports
// this one, so the overlay orchestration lives there; these wrappers
// expose the static query texts above and the pure decode/build pieces
// without duplicating any rule. Wrappers that take the unexported
// modulePrefixMap, moduleResolutionConfidenceMap, or unresolvedRecorder
// types follow the UnresolvedRecorder precedent: callers pass values
// obtained opaquely from other wrappers without naming their types.

// TerraformBackendFactContext is the decoded backend/variable/local
// context of one repo generation's file facts. See
// terraformBackendFactContext.
type TerraformBackendFactContext = terraformBackendFactContext

// DecodeTerraformBackendFactContext decodes one backend-context payload
// (the object shape the overlay queries select, or the bare array shape
// the row scanner tolerates). See decodeTerraformBackendFactContext.
func DecodeTerraformBackendFactContext(rawContext []byte) (TerraformBackendFactContext, error) {
	return decodeTerraformBackendFactContext(rawContext)
}

// MergeTerraformBackendFactContext appends src's entries onto dst. See
// mergeTerraformBackendFactContext.
func MergeTerraformBackendFactContext(dst, src TerraformBackendFactContext) TerraformBackendFactContext {
	return mergeTerraformBackendFactContext(dst, src)
}

// TerraformBackendCandidatesFromContext derives discovery candidates for
// one repo generation. See terraformBackendCandidatesFromContext.
func TerraformBackendCandidatesFromContext(
	repoID string,
	repoLocalPath string,
	contextValue TerraformBackendFactContext,
) []coretfstate.DiscoveryCandidate {
	return terraformBackendCandidatesFromContext(repoID, repoLocalPath, contextValue)
}

// MatchingBackendRowsFromCandidates converts one repo-generation context
// into canonical backend rows for the composite key. See
// matchingBackendRowsFromCandidates.
func MatchingBackendRowsFromCandidates(
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	candidates []coretfstate.DiscoveryCandidate,
	backendKind string,
	locatorHash string,
) []tfstatebackend.TerraformBackendRow {
	return matchingBackendRowsFromCandidates(repoID, scopeID, generationID, observedAt, candidates, backendKind, locatorHash)
}

// AppendMatchingBackendRowsByKeysFromCandidates appends canonical backend rows
// matching any requested (backend_kind, locator_hash) key in keySet.
func AppendMatchingBackendRowsByKeysFromCandidates(
	out map[tfstatebackend.BackendLocatorKey][]tfstatebackend.TerraformBackendRow,
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	candidates []coretfstate.DiscoveryCandidate,
	keySet map[tfstatebackend.BackendLocatorKey]struct{},
) {
	appendMatchingBackendRowsByKeysFromCandidates(out, repoID, scopeID, generationID, observedAt, candidates, keySet)
}

// NormalizeStateKeySet trims and deduplicates state-key lookups, dropping
// blank ones. See normalizeStateKeySet.
func NormalizeStateKeySet(keys []tfstatebackend.BackendStateKey) map[tfstatebackend.BackendStateKey]struct{} {
	return normalizeStateKeySet(keys)
}

// AppendStateKeyOwnersFromContext appends StateKeyOwner rows for every
// requested key one repo-generation context declares. See
// appendStateKeyOwnersFromContext.
func AppendStateKeyOwnersFromContext(
	out map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner,
	repoID, scopeID, generationID string,
	observedAt time.Time,
	repoLocalPath string,
	contextValue TerraformBackendFactContext,
	keySet map[tfstatebackend.BackendStateKey]struct{},
) {
	appendStateKeyOwnersFromContext(out, repoID, scopeID, generationID, observedAt, repoLocalPath, contextValue, keySet)
}

// NormalizeBackendLocatorKeySet validates and deduplicates batched backend lookup keys.
func NormalizeBackendLocatorKeySet(keys []tfstatebackend.BackendLocatorKey) (map[tfstatebackend.BackendLocatorKey]struct{}, error) {
	return normalizeBackendLocatorKeySet(keys)
}

// TerraformBackendReadCanonical names the canonical ownership read label
// for eshu_dp_terraform_backend_canonical_read_duration_seconds. See
// terraformBackendReadCanonical.
const TerraformBackendReadCanonical = terraformBackendReadCanonical

// RecordBackendRead records one sample of the backend ownership read
// duration sensor. The caller MUST be one of the closed
// TerraformBackendCaller* constants; anything else is reported as unknown.
// See recordBackendRead.
func RecordBackendRead(
	ctx context.Context,
	inst *telemetry.Instruments,
	read string,
	caller string,
	started time.Time,
	failed bool,
) {
	recordBackendRead(ctx, inst, read, caller, started, failed)
}

// DecodeConfigResourceEntries decodes one terraform_resources payload
// array. See decodeJSONArray.
func DecodeConfigResourceEntries(raw []byte) ([]map[string]any, error) {
	return decodeJSONArray(raw, "terraform_resources")
}

// DecodeModuleCallEntries decodes one terraform_modules payload array.
// See decodeJSONArray.
func DecodeModuleCallEntries(raw []byte) ([]map[string]any, error) {
	return decodeJSONArray(raw, "terraform_modules")
}

// EmitConfigRowsForEntry projects one parser-emitted terraform_resources
// entry into the address map. See emitConfigRowsForEntry.
func EmitConfigRowsForEntry(
	entry map[string]any,
	prefixMap modulePrefixMap,
	confidenceMap moduleResolutionConfidenceMap,
	out map[string]*tfconfigstate.ResourceRow,
) {
	emitConfigRowsForEntry(entry, prefixMap, confidenceMap, out)
}

// ModulePrefixMapFromPayloads builds the module-prefix and confidence
// maps from already-merged module payloads. See
// buildModulePrefixMapFromEntries.

// ModuleEntriesFromPayloads decodes raw terraform_modules payload arrays into
// moduleCallEntry items for both module-prefix resolution and external module
// call attribution across delta-active overlays.
func ModuleEntriesFromPayloads(payloads [][]byte) ([]moduleCallEntry, error) {
	var entries []moduleCallEntry
	for _, raw := range payloads {
		decoded, err := decodeJSONArray(raw, "terraform_modules")
		if err != nil {
			return nil, err
		}
		entries = append(entries, moduleCallEntriesFromDecoded(decoded)...)
	}
	return entries, nil
}

// ModulePrefixMapFromEntries builds the module-prefix and confidence maps from
// already-decoded moduleCallEntry values.
func ModulePrefixMapFromEntries(
	ctx context.Context,
	entries []moduleCallEntry,
	recorder unresolvedRecorder,
) (modulePrefixMap, moduleResolutionConfidenceMap, error) {
	return buildModulePrefixMapFromEntries(ctx, entries, recorder)
}

// ModulePrefixMapFromPayloads decodes raw terraform_module_call fact payloads
// and builds module-prefix and resolution-confidence lookup maps.
func ModulePrefixMapFromPayloads(
	ctx context.Context,
	payloads [][]byte,
	recorder unresolvedRecorder,
) (modulePrefixMap, moduleResolutionConfidenceMap, error) {
	entries, err := ModuleEntriesFromPayloads(payloads)
	if err != nil {
		return nil, nil, err
	}
	return buildModulePrefixMapFromEntries(ctx, entries, recorder)
}

// OverlaidConfig carries a delta-overlaid current-config read back into
// the drift join: the decoded address map plus the overlaid
// module-prefix maps the prior-config rename detection needs. Built by
// NewOverlaidConfig; fields stay unexported because only this package
// reads them.
type OverlaidConfig struct {
	byAddress       map[string]*tfconfigstate.ResourceRow
	prefixMap       modulePrefixMap
	confidenceMap   moduleResolutionConfidenceMap
	moduleEntries   []moduleCallEntry
	hasModules      bool
	resourceEntries []map[string]any
	hasResources    bool
}

// WithModuleEntries attaches delta-overlaid module call entries so
// LoadExternalModuleCalls observes delta-active generations consistently.
func (c OverlaidConfig) WithModuleEntries(entries []moduleCallEntry) OverlaidConfig {
	c.moduleEntries = entries
	c.hasModules = true
	return c
}

// WithResourceEntries attaches delta-overlaid raw resource entries so
// subdir-scoped cross-repo module loads honor delta-active generations.
func (c OverlaidConfig) WithResourceEntries(entries []map[string]any) OverlaidConfig {
	c.resourceEntries = entries
	c.hasResources = true
	return c
}

// ConfigByAddress exposes the overlay-merged config rows by address for
// consumers that join config without the tfstate loader's drift pipeline
// (AWS/multicloud runtime drift). The map is the seam's own storage;
// callers must not mutate it.
func (c OverlaidConfig) ConfigByAddress() map[string]*tfconfigstate.ResourceRow {
	return c.byAddress
}

// ConfigByAddressForSubdir scopes delta-overlaid module calls and resource
// entries to subdir (or returns ConfigByAddress when subdir is empty or ".").
func (c OverlaidConfig) ConfigByAddressForSubdir(
	ctx context.Context,
	subdir string,
) (map[string]*tfconfigstate.ResourceRow, error) {
	cleanSubdir := strings.Trim(path.Clean(strings.TrimSpace(subdir)), "/")
	if cleanSubdir == "" || cleanSubdir == "." {
		return c.byAddress, nil
	}
	if !c.hasResources {
		return map[string]*tfconfigstate.ResourceRow{}, nil
	}
	scopedModules := make([]moduleCallEntry, 0, len(c.moduleEntries))
	for _, entry := range c.moduleEntries {
		relPath, ok := trimSubdirPrefix(entry.path, cleanSubdir)
		if !ok {
			continue
		}
		entry.path = relPath
		scopedModules = append(scopedModules, entry)
	}
	prefixMap, confidenceMap, err := buildModulePrefixMapFromEntries(ctx, scopedModules, nopUnresolvedRecorder{})
	if err != nil {
		return nil, err
	}
	out := map[string]*tfconfigstate.ResourceRow{}
	for _, entry := range c.resourceEntries {
		relPath, ok := trimSubdirPrefix(CoerceJSONString(entry["path"]), cleanSubdir)
		if !ok {
			continue
		}
		scoped := make(map[string]any, len(entry))
		for k, v := range entry {
			scoped[k] = v
		}
		scoped["path"] = relPath
		emitConfigRowsForEntry(scoped, prefixMap, confidenceMap, out)
	}
	return out, nil
}

// ExternalModuleCalls extracts preserved non-local module call metadata from
// the overlay-merged module entries when present.
func (c OverlaidConfig) ExternalModuleCalls(ctx context.Context, owningRepoID string) ([]ExternalModuleCall, error) {
	if !c.hasModules || len(c.moduleEntries) == 0 {
		return nil, nil
	}
	return extractExternalModuleCalls(ctx, owningRepoID, c.moduleEntries)
}

// NewOverlaidConfig bundles overlay-merged config with its prefix maps.
// Callers pass prefix values obtained opaquely from
// ModulePrefixMapFromPayloads without naming their types.
func NewOverlaidConfig(
	byAddress map[string]*tfconfigstate.ResourceRow,
	prefixMap modulePrefixMap,
	confidenceMap moduleResolutionConfidenceMap,
) OverlaidConfig {
	return OverlaidConfig{byAddress: byAddress, prefixMap: prefixMap, confidenceMap: confidenceMap}
}

// ActiveStateSnapshot returns the active snapshot's lineage, serial, and
// generation id. See loadActiveStateSnapshot.
func (l PostgresDriftEvidenceLoader) ActiveStateSnapshot(
	ctx context.Context,
	scopeID string,
) (lineage string, serial int64, generationID string, ok bool, err error) {
	meta, ok, err := l.loadActiveStateSnapshot(ctx, scopeID)
	if err != nil {
		return "", 0, "", false, fmt.Errorf("read active state snapshot: %w", err)
	}
	if !ok {
		return "", 0, "", false, nil
	}
	return meta.lineage, meta.serial, meta.generationID, true, nil
}

// PriorStateSnapshot returns the serial-1 snapshot. See
// loadPriorStateSnapshot.
func (l PostgresDriftEvidenceLoader) PriorStateSnapshot(
	ctx context.Context,
	scopeID string,
	priorSerial int64,
) (lineage string, serial int64, generationID string, ok bool, err error) {
	meta, ok, err := l.loadPriorStateSnapshot(ctx, scopeID, priorSerial)
	if err != nil {
		return "", 0, "", false, fmt.Errorf("read prior state snapshot: %w", err)
	}
	if !ok {
		return "", 0, "", false, nil
	}
	return meta.lineage, meta.serial, meta.generationID, true, nil
}

// StateResources returns the state resource rows for one generation. See
// loadStateResources.
func (l PostgresDriftEvidenceLoader) StateResources(
	ctx context.Context,
	scopeID string,
	generationID string,
	lineageRotation bool,
) (map[string]*tfconfigstate.ResourceRow, error) {
	return l.loadStateResources(ctx, scopeID, generationID, lineageRotation)
}

// PriorConfigAddresses returns the prior-generation address set. See
// loadPriorConfigAddresses.
func (l PostgresDriftEvidenceLoader) PriorConfigAddresses(
	ctx context.Context,
	scopeID string,
	currentGenerationID string,
	currentPrefixMap modulePrefixMap,
	recorder unresolvedRecorder,
) (map[string]string, error) {
	return l.loadPriorConfigAddresses(ctx, scopeID, currentGenerationID, currentPrefixMap, recorder)
}

// MergeDriftRows unions the config, state, prior, and prior-config
// address spaces. See mergeDriftRows.
func MergeDriftRows(
	config, state, prior map[string]*tfconfigstate.ResourceRow,
	priorConfigAddresses map[string]string,
) []tfconfigstate.AddressedRow {
	return mergeDriftRows(config, state, prior, priorConfigAddresses)
}

// HasStateOnlyAddress reports whether any state address lacks a config
// row. See hasStateOnlyAddress.
func HasStateOnlyAddress(
	config, state map[string]*tfconfigstate.ResourceRow,
) bool {
	return hasStateOnlyAddress(config, state)
}

// LogPriorConfigWalk emits the per-intent prior-config walk summary. See
// logPriorConfigWalk.
func (l PostgresDriftEvidenceLoader) LogPriorConfigWalk(
	ctx context.Context,
	scopeID string,
	generationID string,
	priorConfig map[string]string,
	merged []tfconfigstate.AddressedRow,
) {
	l.logPriorConfigWalk(ctx, scopeID, generationID, priorConfig, merged)
}

// TerraformBackendReadFiltered names the filtered discovery read label for
// eshu_dp_terraform_backend_canonical_read_duration_seconds. See
// terraformBackendReadFiltered.
const TerraformBackendReadFiltered = terraformBackendReadFiltered

// TerraformStateBackendFiltersJSON encodes normalized discovery backend
// filters for the SQL filter queries. See terraformStateBackendFiltersJSON.
func TerraformStateBackendFiltersJSON(
	filters []coretfstate.DiscoveryBackendFilter,
) (string, error) {
	return terraformStateBackendFiltersJSON(filters)
}

// DecodeTerragruntRemoteStateCandidates decodes one terragrunt_remote_states
// JSON array payload into discovery candidates. See
// decodeTerragruntRemoteStateCandidates.
func DecodeTerragruntRemoteStateCandidates(
	repoID string,
	repoLocalPath string,
	rawRemoteStates []byte,
) ([]coretfstate.DiscoveryCandidate, error) {
	return decodeTerragruntRemoteStateCandidates(repoID, repoLocalPath, rawRemoteStates)
}

// LocalStateCandidateApprovalSet holds the normalized approved local-state
// candidate paths for one discovery query.
type LocalStateCandidateApprovalSet struct {
	entries map[localCandidateKey]string
}

// NewLocalStateCandidateApprovalSet builds an approval set from configured
// local-state candidate references. See approvedLocalStateCandidateSet.
func NewLocalStateCandidateApprovalSet(
	refs []coretfstate.LocalStateCandidateRef,
) LocalStateCandidateApprovalSet {
	return LocalStateCandidateApprovalSet{entries: approvedLocalStateCandidateSet(refs)}
}

// Len reports how many safe approved local-state candidate entries are present.
func (s LocalStateCandidateApprovalSet) Len() int {
	return len(s.entries)
}

// Build projects one repo-local state candidate row into a DiscoveryCandidate
// when it matches the approval set. See buildLocalStateCandidate.
func (s LocalStateCandidateApprovalSet) Build(
	repoID string,
	relativePath string,
	repoRoot string,
) (coretfstate.DiscoveryCandidate, bool) {
	return buildLocalStateCandidate(repoID, relativePath, repoRoot, s.entries)
}

// CleanTerraformStateBackendFilters normalizes backend filters. See
// cleanTerraformStateBackendFilters.
func CleanTerraformStateBackendFilters(
	filters []coretfstate.DiscoveryBackendFilter,
) []coretfstate.DiscoveryBackendFilter {
	return cleanTerraformStateBackendFilters(filters)
}

// AppendMatchingTerraformStateCandidates appends unseen candidates matching
// one of filters. See appendMatchingTerraformStateCandidates.
func AppendMatchingTerraformStateCandidates(
	out []coretfstate.DiscoveryCandidate,
	seen map[string]struct{},
	candidates []coretfstate.DiscoveryCandidate,
	filters []coretfstate.DiscoveryBackendFilter,
) []coretfstate.DiscoveryCandidate {
	return appendMatchingTerraformStateCandidates(out, seen, candidates, filters)
}

// AppendTerraformStateCandidatesWithFilterEnrichment appends unseen
// candidates with filter enrichment. See
// appendTerraformStateCandidatesWithFilterEnrichment.
func AppendTerraformStateCandidatesWithFilterEnrichment(
	out []coretfstate.DiscoveryCandidate,
	seen map[string]struct{},
	candidates []coretfstate.DiscoveryCandidate,
	filters []coretfstate.DiscoveryBackendFilter,
) []coretfstate.DiscoveryCandidate {
	return appendTerraformStateCandidatesWithFilterEnrichment(out, seen, candidates, filters)
}

// ContextNeedsBackendVarInputs reports whether contextValue still holds a
// dynamic S3 backend attribute unresolved by base variables/locals alone.
func ContextNeedsBackendVarInputs(
	repoID string,
	repoLocalPath string,
	contextValue TerraformBackendFactContext,
	requireFullCandidate bool,
) bool {
	return contextNeedsBackendVarInputs(repoID, repoLocalPath, contextValue, requireFullCandidate)
}

// AppendBackendVarInputToContext decodes and appends a *.tfvars/*.tfvars.json
// body or terragrunt_inputs array into dst.
func AppendBackendVarInputToContext(
	dst *TerraformBackendFactContext,
	relPath string,
	content string,
	rawTG []byte,
) {
	appendBackendVarInputToContext(dst, relPath, content, rawTG)
}
