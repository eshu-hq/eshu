// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TerraformStateBackendFactReader reads Git-observed Terraform backend facts
// from active repository generations.
type TerraformStateBackendFactReader struct {
	DB db.Queryer
	// Instruments feeds eshu_dp_terraform_backend_canonical_read_duration_seconds
	// for the filtered discovery read sharing the migration-273 hot arm (#8875
	// observational sensor). Nil-safe: a nil Instruments records no sample and
	// reads behave exactly as before.
	Instruments *telemetry.Instruments
	// Caller names the service that wired this reader for the #10102 caller
	// dimension. It MUST be one of the closed TerraformBackendCaller*
	// constants; anything else (including the zero value) is reported as
	// unknown at emission time.
	Caller string
}

// TerraformStatePriorSnapshotReader reads durable Terraform-state freshness
// metadata from active snapshot facts.
type TerraformStatePriorSnapshotReader struct {
	DB db.Queryer
}

// TerraformStateGitReadinessChecker reports whether Git evidence for a repo
// has an active committed generation.
type TerraformStateGitReadinessChecker struct {
	DB db.Queryer
}

// GitGenerationCommitted implements terraformstate.GitReadinessChecker.
func (c TerraformStateGitReadinessChecker) GitGenerationCommitted(
	ctx context.Context,
	repoID string,
) (bool, error) {
	if c.DB == nil {
		return false, fmt.Errorf("terraform state git readiness database is required")
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return false, nil
	}

	rows, err := c.DB.QueryContext(ctx, terraformStateGitReadinessQuery, repoID)
	if err != nil {
		return false, fmt.Errorf("check terraform state git readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var ready bool
	if rows.Next() {
		if err := rows.Scan(&ready); err != nil {
			return false, fmt.Errorf("check terraform state git readiness: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check terraform state git readiness: %w", err)
	}
	return ready, nil
}

// TerraformStatePriorSnapshotMetadata implements terraformstate.PriorSnapshotMetadataReader.
func (r TerraformStatePriorSnapshotReader) TerraformStatePriorSnapshotMetadata(
	ctx context.Context,
	states []terraformstate.StateKey,
) (map[terraformstate.StateKey]terraformstate.PriorSnapshotMetadata, error) {
	if r.DB == nil {
		return nil, fmt.Errorf("terraform state prior snapshot database is required")
	}
	byHash := map[string]terraformstate.StateKey{}
	hashes := make([]string, 0, len(states))
	for _, state := range states {
		if state.BackendKind != terraformstate.BackendS3 {
			continue
		}
		hash := terraformstate.LocatorHash(state)
		if _, ok := byHash[hash]; ok {
			continue
		}
		byHash[hash] = state
		hashes = append(hashes, hash)
	}
	if len(hashes) == 0 {
		return map[terraformstate.StateKey]terraformstate.PriorSnapshotMetadata{}, nil
	}

	rows, err := r.DB.QueryContext(ctx, listTerraformStatePriorSnapshotMetadataQuery, hashes)
	if err != nil {
		return nil, fmt.Errorf("list terraform state prior snapshot metadata: %w", err)
	}
	defer func() { _ = rows.Close() }()

	metadata := map[terraformstate.StateKey]terraformstate.PriorSnapshotMetadata{}
	for rows.Next() {
		var locatorHash string
		var etag string
		var generationID string
		if err := rows.Scan(&locatorHash, &etag, &generationID); err != nil {
			return nil, fmt.Errorf("list terraform state prior snapshot metadata: %w", err)
		}
		state, ok := byHash[locatorHash]
		if !ok {
			continue
		}
		if _, seen := metadata[state]; seen {
			continue
		}
		metadata[state] = terraformstate.PriorSnapshotMetadata{ETag: etag, GenerationID: generationID}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list terraform state prior snapshot metadata: %w", err)
	}
	return metadata, nil
}

// TerraformStateCandidates implements terraformstate.BackendFactReader.
func (r TerraformStateBackendFactReader) TerraformStateCandidates(
	ctx context.Context,
	query terraformstate.DiscoveryQuery,
) ([]terraformstate.DiscoveryCandidate, error) {
	if r.DB == nil {
		return nil, fmt.Errorf("terraform state backend facts database is required")
	}
	repoIDs := filters.CleanFactKinds(query.RepoIDs)
	filters := cleanTerraformStateBackendFilters(query.BackendFilters)
	if len(repoIDs) == 0 && len(filters) == 0 {
		return nil, nil
	}
	if len(repoIDs) == 0 {
		return r.filteredTerraformStateCandidates(ctx, filters, nil)
	}

	rows, err := r.DB.QueryContext(ctx, listTerraformBackendFactsQuery, repoIDs)
	if err != nil {
		return nil, fmt.Errorf("list terraform state backend facts: %w", err)
	}
	rowCandidates, err := scanTerraformBackendCandidateRows(rows)
	if err != nil {
		return nil, fmt.Errorf("list terraform state backend facts: %w", err)
	}
	candidates := make([]terraformstate.DiscoveryCandidate, 0, len(rowCandidates))
	seen := map[string]struct{}{}
	candidates = appendTerraformStateCandidatesWithFilterEnrichment(candidates, seen, rowCandidates, filters)
	terragruntCandidates, err := r.terragruntRemoteStateCandidates(ctx, repoIDs, seen, filters)
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, terragruntCandidates...)
	localCandidates, err := r.localStateCandidates(ctx, query, seen)
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, localCandidates...)
	filteredCandidates, err := r.filteredTerraformStateCandidates(ctx, filters, seen)
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, filteredCandidates...)
	return candidates, nil
}

// terragruntRemoteStateCandidates queries the parsed Terragrunt remote_state
// rows for the requested repos and translates each row into a
// DiscoveryCandidate with the underlying backend kind. Rows that fail the
// resolver's literal-attribute checks are silently skipped; callers do not
// learn about ambiguous Terragrunt configs from this path because the same
// rows will surface as warning facts elsewhere in the parser pipeline.
func (r TerraformStateBackendFactReader) terragruntRemoteStateCandidates(
	ctx context.Context,
	repoIDs []string,
	seen map[string]struct{},
	filters []terraformstate.DiscoveryBackendFilter,
) ([]terraformstate.DiscoveryCandidate, error) {
	if len(repoIDs) == 0 {
		return nil, nil
	}
	rows, err := r.DB.QueryContext(ctx, listTerragruntRemoteStateFactsQuery, repoIDs)
	if err != nil {
		return nil, fmt.Errorf("list terragrunt remote_state facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var candidates []terraformstate.DiscoveryCandidate
	for rows.Next() {
		rowCandidates, scanErr := scanTerragruntRemoteStateCandidates(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list terragrunt remote_state facts: %w", scanErr)
		}
		candidates = appendTerraformStateCandidatesWithFilterEnrichment(candidates, seen, rowCandidates, filters)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list terragrunt remote_state facts: %w", err)
	}
	return candidates, nil
}

// scanTerragruntRemoteStateCandidates decodes one row of remote_state payloads
// and converts each entry through the typed resolver. The query joins the
// repository fact's local_path so the resolver can compute repo-relative
// paths for local-backend candidates; rows from a generation that lacks a
// repository fact arrive with an empty repoLocalPath, which the resolver
// rejects for local backends but tolerates for S3 backends.
func scanTerragruntRemoteStateCandidates(rows db.Rows) ([]terraformstate.DiscoveryCandidate, error) {
	var repoID string
	var repoLocalPath string
	var rawRemoteStates []byte
	if err := rows.Scan(&repoID, &repoLocalPath, &rawRemoteStates); err != nil {
		return nil, err
	}
	return decodeTerragruntRemoteStateCandidates(repoID, repoLocalPath, rawRemoteStates)
}

func decodeTerragruntRemoteStateCandidates(
	repoID string,
	repoLocalPath string,
	rawRemoteStates []byte,
) ([]terraformstate.DiscoveryCandidate, error) {
	var entries []map[string]any
	if err := json.Unmarshal(rawRemoteStates, &entries); err != nil {
		return nil, fmt.Errorf("decode terragrunt_remote_states for repo %q: %w", repoID, err)
	}

	candidates := make([]terraformstate.DiscoveryCandidate, 0, len(entries))
	for _, entry := range entries {
		candidate, ok := terraformstate.TerragruntRemoteStateCandidate(repoID, repoLocalPath, entry)
		if !ok {
			continue
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func (r TerraformStateBackendFactReader) localStateCandidates(
	ctx context.Context,
	query terraformstate.DiscoveryQuery,
	seen map[string]struct{},
) ([]terraformstate.DiscoveryCandidate, error) {
	if !query.IncludeLocalStateCandidates || len(query.ApprovedLocalCandidates) == 0 {
		return nil, nil
	}
	repoIDs := filters.CleanFactKinds(query.RepoIDs)
	if len(repoIDs) == 0 {
		return nil, nil
	}
	approved := approvedLocalStateCandidateSet(query.ApprovedLocalCandidates)
	if len(approved) == 0 {
		return nil, nil
	}
	rows, err := r.DB.QueryContext(ctx, listTerraformStateLocalCandidateFactsQuery, repoIDs)
	if err != nil {
		return nil, fmt.Errorf("list terraform state local candidate facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var candidates []terraformstate.DiscoveryCandidate
	for rows.Next() {
		candidate, ok, scanErr := scanTerraformStateLocalCandidate(rows, approved)
		if scanErr != nil {
			return nil, fmt.Errorf("list terraform state local candidate facts: %w", scanErr)
		}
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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list terraform state local candidate facts: %w", err)
	}
	return candidates, nil
}

func approvedLocalStateCandidateSet(refs []terraformstate.LocalStateCandidateRef) map[localCandidateKey]string {
	approved := map[localCandidateKey]string{}
	for _, ref := range refs {
		key := localCandidateKey{
			repoID:       strings.TrimSpace(ref.RepoID),
			relativePath: cleanFactRelativePath(ref.RelativePath),
		}
		if key.repoID == "" || !isSafeFactRelativePath(key.relativePath) {
			continue
		}
		approved[key] = strings.TrimSpace(ref.TargetScopeID)
	}
	return approved
}

type localCandidateKey struct {
	repoID       string
	relativePath string
}

func scanTerraformStateLocalCandidate(
	rows db.Rows,
	approved map[localCandidateKey]string,
) (terraformstate.DiscoveryCandidate, bool, error) {
	var repoID string
	var relativePath string
	var repoRoot string
	if err := rows.Scan(&repoID, &relativePath, &repoRoot); err != nil {
		return terraformstate.DiscoveryCandidate{}, false, err
	}
	candidate, ok := buildLocalStateCandidate(repoID, relativePath, repoRoot, approved)
	return candidate, ok, nil
}

func buildLocalStateCandidate(
	repoID string,
	relativePath string,
	repoRoot string,
	approved map[localCandidateKey]string,
) (terraformstate.DiscoveryCandidate, bool) {
	key := localCandidateKey{
		repoID:       strings.TrimSpace(repoID),
		relativePath: cleanFactRelativePath(relativePath),
	}
	if !isSafeFactRelativePath(key.relativePath) {
		return terraformstate.DiscoveryCandidate{}, false
	}
	targetScopeID, ok := approved[key]
	if !ok {
		return terraformstate.DiscoveryCandidate{}, false
	}
	repoRoot = strings.TrimSpace(repoRoot)
	if repoRoot == "" {
		return terraformstate.DiscoveryCandidate{}, false
	}
	absolutePath := filepath.Clean(filepath.Join(repoRoot, filepath.FromSlash(key.relativePath)))
	return terraformstate.DiscoveryCandidate{
		State: terraformstate.StateKey{
			BackendKind: terraformstate.BackendLocal,
			Locator:     absolutePath,
		},
		Source:        terraformstate.DiscoveryCandidateSourceGitLocalFile,
		TargetScopeID: strings.TrimSpace(targetScopeID),
		RepoID:        key.repoID,
		RelativePath:  key.relativePath,
		StateInVCS:    true,
	}, true
}

func scanTerraformBackendFactContext(rows db.Rows) (string, terraformBackendFactContext, error) {
	var repoID string
	var rawContext []byte
	if err := rows.Scan(&repoID, &rawContext); err != nil {
		return "", terraformBackendFactContext{}, err
	}
	contextValue, err := decodeTerraformBackendFactContext(rawContext)
	if err != nil {
		return "", terraformBackendFactContext{}, fmt.Errorf("decode terraform_backends for repo %q: %w", repoID, err)
	}
	return strings.TrimSpace(repoID), contextValue, nil
}

func cleanFactRelativePath(path string) string {
	path = strings.TrimSpace(strings.ReplaceAll(path, "\\", "/"))
	for strings.Contains(path, "//") {
		path = strings.ReplaceAll(path, "//", "/")
	}
	path = strings.TrimPrefix(path, "./")
	return strings.Trim(path, "/")
}

func isSafeFactRelativePath(path string) bool {
	if path == "" || filepath.IsAbs(path) {
		return false
	}
	for _, segment := range strings.Split(filepath.ToSlash(path), "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}
