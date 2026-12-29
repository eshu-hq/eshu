// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

const supplyChainImpactContainerImageIdentityFactKind = "reducer_container_image_identity"

// SupplyChainImpactPayloadPageSize is how many resolved fact IDs one payload
// page fetches by composite primary key.
const SupplyChainImpactPayloadPageSize = 500

// DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall bounds the
// vulnerability.suppression rows one active supply-chain impact load returns
// before reporting truncation.
const DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall = 2000

// SupplyChainImpactResolvedID pairs a resolved fact_id with its immutable
// domain_family derived from facts.DomainFamilyForFactKind so payload page
// hydration probes each partition by composite primary key.
type SupplyChainImpactResolvedID struct {
	// ID is the resolved fact_id.
	ID string
	// DomainFamily is the fact's LIST-partition domain_family.
	DomainFamily string
}

// SupplyChainImpactBranchRow holds one (fact_id, fact_kind) row returned by a
// supply-chain impact ID-resolution branch.
type SupplyChainImpactBranchRow struct {
	id   string
	kind string
}

// SupplyChainImpactHooks connects supply-chain impact branch resolution in
// facts/active with the root-owned payload hydration, file fold, identity
// stream, and telemetry hooks.
type SupplyChainImpactHooks struct {
	// MaxSuppressionRows overrides DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall when positive.
	MaxSuppressionRows int
	// LoadPayloadPages fetches resolved core or suppression fact payloads.
	LoadPayloadPages func(ctx context.Context, queryer db.Queryer, ids []SupplyChainImpactResolvedID, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, retainedLimit int64) ([]facts.Envelope, error)
	// FoldFilePages streams and folds resolved file facts into fold.
	FoldFilePages func(ctx context.Context, queryer db.Queryer, ids []string, fold contractsupply.FileFoldSnapshot, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) error
	// LoadIdentityStream pages the canonical container-image identity support stream.
	LoadIdentityStream func(ctx context.Context, queryer db.Queryer, filter contractsupply.SupplyChainImpactFactFilter, stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats) ([]facts.Envelope, error)
	// RecordLoad emits per-branch metrics and foreign-key guard warnings.
	RecordLoad func(ctx context.Context, filter contractsupply.SupplyChainImpactFactFilter, stats contractsupply.SupplyChainImpactActiveEvidenceLoadStats)
}

type supplyChainImpactResolvedIDs struct {
	core         []SupplyChainImpactResolvedID
	files        []string
	suppressions []SupplyChainImpactResolvedID
}

// LowerCleanedStringFilterValues lowercases every value and runs
// pgshared.CleanStringFilterValues so the result is a stable bind-ready set
// for normalized suppression identity predicates.
func LowerCleanedStringFilterValues(values []string) []string {
	lowered := make([]string, 0, len(values))
	for _, value := range values {
		lowered = append(lowered, strings.ToLower(value))
	}
	return pgshared.CleanStringFilterValues(lowered)
}

// ListActiveSupplyChainImpactFactsWithStats resolves active supply-chain
// impact evidence fact IDs via factimpact.Branches, hydrates payloads and folds
// files through hooks inside one read-only repeatable-read snapshot (routed
// through env.LSN when configured), and returns per-branch load stats.
func ListActiveSupplyChainImpactFactsWithStats(
	ctx context.Context,
	env Env,
	filter contractsupply.SupplyChainImpactFactFilter,
	hooks SupplyChainImpactHooks,
) ([]facts.Envelope, contractsupply.SupplyChainImpactActiveEvidenceLoadStats, error) {
	var stats contractsupply.SupplyChainImpactActiveEvidenceLoadStats
	if env.DB == nil {
		return nil, stats, fmt.Errorf("fact store database is required")
	}
	NormalizeSupplyChainImpactFactFilter(&filter)
	if SupplyChainImpactFactFilterEmpty(filter) {
		return nil, stats, nil
	}
	maxSuppressions := hooks.MaxSuppressionRows
	if maxSuppressions <= 0 {
		maxSuppressions = DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall
	}
	var loaded []facts.Envelope
	lsnReader := env.activeLSNReader()
	err := pgshared.WithLSNFencedOrRepeatableRead(
		ctx,
		env.DB,
		lsnReader,
		func(lsnCtx context.Context) (string, error) {
			return pgshared.ResolveCurrentPrimaryWALMinLSN(lsnCtx, env.DB)
		},
		func(attemptCtx context.Context, queryer db.Queryer) error {
			var attemptStats contractsupply.SupplyChainImpactActiveEvidenceLoadStats
			attemptFilter := filter
			var attemptFold contractsupply.FileFoldSnapshot
			if filter.FileFold != nil {
				if lsnReader != nil {
					attemptFold = filter.FileFold.Clone()
					attemptFilter.FileFold = attemptFold
				} else {
					attemptFold = filter.FileFold
				}
			}
			resolved, err := resolveSupplyChainImpactFactIDs(attemptCtx, queryer, env.StaticSnapshot, attemptFilter, maxSuppressions, &attemptStats)
			if err != nil {
				return err
			}
			core, err := hooks.LoadPayloadPages(attemptCtx, queryer, resolved.core, &attemptStats, attemptFilter.PayloadBytesLimit)
			if err != nil {
				return err
			}
			if err := hooks.FoldFilePages(attemptCtx, queryer, resolved.files, attemptFilter.FileFold, &attemptStats); err != nil {
				return err
			}
			identity, err := hooks.LoadIdentityStream(attemptCtx, queryer, attemptFilter, &attemptStats)
			if err != nil {
				return err
			}
			suppressions, err := hooks.LoadPayloadPages(attemptCtx, queryer, resolved.suppressions, &attemptStats, attemptFilter.PayloadBytesLimit)
			if err != nil {
				return err
			}
			attemptLoaded := make([]facts.Envelope, 0, len(core)+len(identity)+len(suppressions))
			attemptLoaded = append(append(append(attemptLoaded, core...), identity...), suppressions...)
			if filter.FileFold != nil && attemptFold != nil && attemptFold != filter.FileFold {
				filter.FileFold.ReplaceFrom(attemptFold)
			}
			loaded = attemptLoaded
			stats = attemptStats
			return nil
		},
	)
	if err != nil {
		return nil, contractsupply.SupplyChainImpactActiveEvidenceLoadStats{}, err
	}
	if hooks.RecordLoad != nil {
		hooks.RecordLoad(ctx, filter, stats)
	}
	return loaded, stats, nil
}

func resolveSupplyChainImpactFactIDs(
	ctx context.Context,
	queryer db.Queryer,
	staticSnapshot bool,
	filter contractsupply.SupplyChainImpactFactFilter,
	maxSuppressions int,
	stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) (supplyChainImpactResolvedIDs, error) {
	values := supplyChainImpactParamValuesWithLimit(filter, maxSuppressions)
	for _, resolution := range []struct {
		repositories        []string
		scopes, generations factimpact.Param
	}{
		{filter.RepositoryIDs, factimpact.RepositoryScopeIDs, factimpact.RepositoryGenerationIDs},
		{filter.FileRepositoryIDs, factimpact.FileRepositoryScopeIDs, factimpact.FileRepositoryGenerationIDs},
	} {
		scopes, generations, err := resolveSupplyChainImpactScopes(ctx, queryer, resolution.repositories, stats)
		if err != nil {
			return supplyChainImpactResolvedIDs{}, err
		}
		values[resolution.scopes], values[resolution.generations] = scopes, generations
	}
	seen := map[string]struct{}{}
	var resolved supplyChainImpactResolvedIDs
	branches := factimpact.Branches()
	if staticSnapshot {
		branches = factimpact.ProtectedStaticBranches()
	}
	for _, branch := range branches {
		if filter.AssetOwnedOnly && factimpact.AssetOwnedFleetConsumerBranches[branch.Name] {
			continue
		}
		if filter.AssetOwnedOnly && branch.Name == factimpact.BranchForeignKeyGuard {
			branch.SQL = factimpact.AssetOwnedGuardSQL(branch)
		}
		bound := SupplyChainImpactBranchValues(branch, values, filter)
		if !SupplyChainImpactBranchRuns(branch, bound) {
			continue
		}
		rows, err := SupplyChainImpactBranchStatements(ctx, queryer, branch, bound, stats)
		if err != nil {
			return supplyChainImpactResolvedIDs{}, err
		}
		if branch.Shape == factimpact.ShapeGuard {
			stats.GuardRows += len(rows)
			for _, row := range rows {
				if !slices.Contains(stats.GuardKinds, row.kind) {
					stats.GuardKinds = append(stats.GuardKinds, row.kind)
				}
			}
			slices.Sort(stats.GuardKinds)
		}
		for _, row := range rows {
			isSuppression := row.kind == chain.VulnerabilitySuppressionFactKind
			if isSuppression != branch.ReturnsSuppressions {
				return supplyChainImpactResolvedIDs{}, fmt.Errorf(
					"list active supply chain impact facts: branch %s returned %s fact %q", branch.Name, row.kind, row.id)
			}
			if row.kind == supplyChainImpactContainerImageIdentityFactKind {
				return supplyChainImpactResolvedIDs{}, fmt.Errorf(
					"list active supply chain impact facts: branch %s returned identity fact %q", branch.Name, row.id)
			}
			if _, duplicate := seen[row.id]; duplicate {
				continue
			}
			domainFamily, err := facts.DomainFamilyForFactKind(row.kind)
			if err != nil {
				return supplyChainImpactResolvedIDs{}, fmt.Errorf(
					"list active supply chain impact facts: branch %s resolved unmapped kind %q for fact %q: %w",
					branch.Name, row.kind, row.id, err)
			}
			seen[row.id] = struct{}{}
			if isSuppression {
				resolved.suppressions = append(resolved.suppressions, SupplyChainImpactResolvedID{ID: row.id, DomainFamily: domainFamily})
			} else if filter.FileFold != nil && row.kind == factload.FactKindFile {
				resolved.files = append(resolved.files, row.id)
			} else {
				resolved.core = append(resolved.core, SupplyChainImpactResolvedID{ID: row.id, DomainFamily: domainFamily})
			}
		}
	}
	byteOrder := func(left, right string) int { return bytes.Compare([]byte(left), []byte(right)) }
	resolvedByteOrder := func(left, right SupplyChainImpactResolvedID) int {
		return bytes.Compare([]byte(left.ID), []byte(right.ID))
	}
	slices.SortFunc(resolved.core, resolvedByteOrder)
	slices.SortFunc(resolved.files, byteOrder)
	slices.SortFunc(resolved.suppressions, resolvedByteOrder)
	if len(resolved.suppressions) > maxSuppressions {
		resolved.suppressions = resolved.suppressions[:maxSuppressions]
		stats.SuppressionTruncated = true
	}
	stats.ResolvedFactIDs = len(resolved.core) + len(resolved.files) + len(resolved.suppressions)
	return resolved, nil
}

// SupplyChainImpactBranchValues returns the bind map for one branch, rebinding
// affected_product_criteria, affected_package_package_id,
// affected_package_purl, and foreign_key_guard to owned/exempt lists when seed
// lists are present.
func SupplyChainImpactBranchValues(
	branch factimpact.Branch,
	values map[factimpact.Param]any,
	filter contractsupply.SupplyChainImpactFactFilter,
) map[factimpact.Param]any {
	rebindCriteria := len(filter.SeedProductCriteria) > 0 &&
		(branch.Name == factimpact.BranchAffectedProductCriteria || branch.Name == factimpact.BranchForeignKeyGuard)
	rebindPackages := (len(filter.SeedPackageIDs) > 0 || len(filter.SeedPURLs) > 0) &&
		(branch.Name == factimpact.BranchAffectedPackagePackageID ||
			branch.Name == factimpact.BranchAffectedPackagePURL ||
			branch.Name == factimpact.BranchForeignKeyGuard)
	if !rebindCriteria && !rebindPackages {
		return values
	}
	rebound := make(map[factimpact.Param]any, len(values)+1)
	for param, list := range values {
		rebound[param] = list
	}
	if rebindCriteria {
		rebound[factimpact.ProductCriteria] = filter.ProductCriteria
	}
	if rebindPackages {
		rebound[factimpact.PackageIDs] = filter.PackageIDs
		rebound[factimpact.PURLs] = filter.PURLs
		rebound[factimpact.LowerPackageIDs] = LowerCleanedStringFilterValues(filter.PackageIDs)
		rebound[factimpact.LowerPURLs] = LowerCleanedStringFilterValues(filter.PURLs)
	}
	return rebound
}

// SupplyChainImpactParamValues maps every factimpact catalog input to its
// bound list using DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall.
func SupplyChainImpactParamValues(filter contractsupply.SupplyChainImpactFactFilter) map[factimpact.Param]any {
	return supplyChainImpactParamValuesWithLimit(filter, DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall)
}

func supplyChainImpactParamValuesWithLimit(
	filter contractsupply.SupplyChainImpactFactFilter,
	maxSuppressions int,
) map[factimpact.Param]any {
	packageIDs := unionSupplyChainImpactStrings(filter.PackageIDs, filter.SeedPackageIDs)
	purls := unionSupplyChainImpactStrings(filter.PURLs, filter.SeedPURLs)
	return map[factimpact.Param]any{
		factimpact.PackageIDs:          packageIDs,
		factimpact.PURLs:               purls,
		factimpact.CVEIDs:              filter.CVEIDs,
		factimpact.AdvisoryIDs:         filter.AdvisoryIDs,
		factimpact.SubjectDigests:      filter.SubjectDigests,
		factimpact.ProductCriteria:     unionSupplyChainImpactStrings(filter.ProductCriteria, filter.SeedProductCriteria),
		factimpact.DocumentIDs:         filter.DocumentIDs,
		factimpact.RepositoryIDs:       filter.RepositoryIDs,
		factimpact.ImageRefs:           filter.ImageRefs,
		factimpact.FileRepositoryIDs:   filter.FileRepositoryIDs,
		factimpact.LowerPackageIDs:     LowerCleanedStringFilterValues(packageIDs),
		factimpact.LowerPURLs:          LowerCleanedStringFilterValues(purls),
		factimpact.LowerCVEIDs:         LowerCleanedStringFilterValues(filter.CVEIDs),
		factimpact.LowerSubjectDigests: LowerCleanedStringFilterValues(filter.SubjectDigests),
		factimpact.LowerRepositoryIDs:  LowerCleanedStringFilterValues(filter.RepositoryIDs),
		factimpact.LowerAdvisoryIDs:    LowerCleanedStringFilterValues(filter.AdvisoryIDs),
		factimpact.SuppressionLimit:    maxSuppressions + 1,
		factimpact.UpstreamCVEIDs:      filter.UpstreamCVEIDs,
		factimpact.AliasIDs:            filter.AliasIDs,
		factimpact.LowerAliasIDs:       LowerCleanedStringFilterValues(filter.AliasIDs),
	}
}

// SupplyChainImpactBranchRuns reports whether any input gating branch is a
// non-empty list.
func SupplyChainImpactBranchRuns(branch factimpact.Branch, values map[factimpact.Param]any) bool {
	for _, param := range branch.RunWhen {
		if list, ok := values[param].([]string); ok && len(list) > 0 {
			return true
		}
	}
	return false
}

// SupplyChainImpactBranchStatements runs one branch, chunking its bound list
// when MaxListLength is positive, and records one stat per issued statement.
func SupplyChainImpactBranchStatements(
	ctx context.Context,
	queryer db.Queryer,
	branch factimpact.Branch,
	values map[factimpact.Param]any,
	stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) ([]SupplyChainImpactBranchRow, error) {
	run := func(bound map[factimpact.Param]any) ([]SupplyChainImpactBranchRow, error) {
		started := time.Now()
		rows, err := supplyChainImpactBranchRows(ctx, queryer, branch, bound)
		if err != nil {
			return nil, err
		}
		stats.Branches = append(stats.Branches, contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			Branch: branch.Name, Rows: len(rows), Duration: time.Since(started),
		})
		return rows, nil
	}
	if branch.MaxListLength <= 0 {
		return run(values)
	}
	list, ok := values[branch.Params[0]].([]string)
	if !ok {
		return nil, fmt.Errorf("list active supply chain impact facts: branch %s binds non-list param %d", branch.Name, branch.Params[0])
	}
	var out []SupplyChainImpactBranchRow
	for chunk := range slices.Chunk(list, branch.MaxListLength) {
		rows, err := run(map[factimpact.Param]any{branch.Params[0]: chunk})
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

func supplyChainImpactBranchRows(
	ctx context.Context,
	queryer db.Queryer,
	branch factimpact.Branch,
	values map[factimpact.Param]any,
) ([]SupplyChainImpactBranchRow, error) {
	args := make([]any, 0, len(branch.Params))
	for _, param := range branch.Params {
		args = append(args, values[param])
	}
	rows, err := queryer.QueryContext(ctx, branch.SQL, args...)
	if err != nil {
		return nil, fmt.Errorf("list active supply chain impact facts: branch %s: %w", branch.Name, err)
	}
	defer func() { _ = rows.Close() }()
	var out []SupplyChainImpactBranchRow
	for rows.Next() {
		var row SupplyChainImpactBranchRow
		if err := rows.Scan(&row.id, &row.kind); err != nil {
			return nil, fmt.Errorf("list active supply chain impact facts: branch %s: %w", branch.Name, err)
		}
		if row.id == "" {
			return nil, fmt.Errorf("list active supply chain impact facts: branch %s returned an empty fact ID", branch.Name)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active supply chain impact facts: branch %s: %w", branch.Name, err)
	}
	return out, nil
}

func resolveSupplyChainImpactScopes(
	ctx context.Context,
	queryer db.Queryer,
	repositoryIDs []string,
	stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats,
) ([]string, []string, error) {
	if len(repositoryIDs) == 0 {
		return nil, nil, nil
	}
	started := time.Now()
	rows, err := queryer.QueryContext(ctx, factimpact.ScopeResolutionSQL, repositoryIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("list active supply chain impact facts: resolve scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var scopes, generations []string
	for rows.Next() {
		var scopeID, generationID string
		if err := rows.Scan(&scopeID, &generationID); err != nil {
			return nil, nil, fmt.Errorf("list active supply chain impact facts: resolve scopes: %w", err)
		}
		scopes = append(scopes, scopeID)
		generations = append(generations, generationID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("list active supply chain impact facts: resolve scopes: %w", err)
	}
	stats.Branches = append(stats.Branches, contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
		Branch: contractsupply.SupplyChainImpactActiveEvidenceScopeResolution, Rows: len(scopes), Duration: time.Since(started),
	})
	return scopes, generations, nil
}

// NormalizeSupplyChainImpactFactFilter trims, deduplicates, and sorts every
// selector slice in filter.
func NormalizeSupplyChainImpactFactFilter(filter *contractsupply.SupplyChainImpactFactFilter) {
	filter.PackageIDs = pgshared.CleanStringFilterValues(filter.PackageIDs)
	filter.SeedPackageIDs = pgshared.CleanStringFilterValues(filter.SeedPackageIDs)
	filter.PURLs = pgshared.CleanStringFilterValues(filter.PURLs)
	filter.SeedPURLs = pgshared.CleanStringFilterValues(filter.SeedPURLs)
	filter.CVEIDs = pgshared.CleanStringFilterValues(filter.CVEIDs)
	filter.UpstreamCVEIDs = pgshared.CleanStringFilterValues(filter.UpstreamCVEIDs)
	filter.AliasIDs = pgshared.CleanStringFilterValues(filter.AliasIDs)
	filter.AdvisoryIDs = pgshared.CleanStringFilterValues(filter.AdvisoryIDs)
	filter.SubjectDigests = pgshared.CleanStringFilterValues(filter.SubjectDigests)
	filter.DocumentIDs = pgshared.CleanStringFilterValues(filter.DocumentIDs)
	filter.ProductCriteria = pgshared.CleanStringFilterValues(filter.ProductCriteria)
	filter.SeedProductCriteria = pgshared.CleanStringFilterValues(filter.SeedProductCriteria)
	filter.RepositoryIDs = pgshared.CleanStringFilterValues(filter.RepositoryIDs)
	filter.FileRepositoryIDs = pgshared.CleanStringFilterValues(filter.FileRepositoryIDs)
	filter.ImageRefs = pgshared.CleanStringFilterValues(filter.ImageRefs)
}

// SupplyChainImpactFactFilterEmpty reports whether every selector slice in
// filter is empty.
func SupplyChainImpactFactFilterEmpty(filter contractsupply.SupplyChainImpactFactFilter) bool {
	return len(filter.PackageIDs) == 0 && len(filter.SeedPackageIDs) == 0 &&
		len(filter.PURLs) == 0 && len(filter.SeedPURLs) == 0 &&
		len(filter.CVEIDs) == 0 && len(filter.UpstreamCVEIDs) == 0 && len(filter.AliasIDs) == 0 && len(filter.AdvisoryIDs) == 0 && len(filter.SubjectDigests) == 0 &&
		len(filter.DocumentIDs) == 0 && len(filter.ProductCriteria) == 0 && len(filter.SeedProductCriteria) == 0 &&
		len(filter.RepositoryIDs) == 0 && len(filter.FileRepositoryIDs) == 0 &&
		len(filter.ImageRefs) == 0
}

func unionSupplyChainImpactStrings(owned, seed []string) []string {
	out := make([]string, 0, len(owned)+len(seed))
	out = append(out, owned...)
	out = append(out, seed...)
	slices.Sort(out)
	return slices.Compact(out)
}
