// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// SupplyChainImpactSupportsBackfillMarker names the retired Gen-1 supports
// backfill's marker row. Nothing writes it after migration 358; the winners
// maintainer still reads its completed_at to decide whether the first ready
// tick after the historical backfill owed a full resweep.
const SupplyChainImpactSupportsBackfillMarker = "supply_chain_impact_finding_supports_v1"

// SupplyChainImpactSupportsBackfillDefaultVerifySlice bounds the supports
// one verification slice of an online fill reads.
const SupplyChainImpactSupportsBackfillDefaultVerifySlice = 20000

// SupplyChainImpactSupportsBackfillEnsureMarkerSQL creates a fill's marker
// row on its first step.
const SupplyChainImpactSupportsBackfillEnsureMarkerSQL = `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version)
VALUES ($1, $2)
ON CONFLICT (marker_name) DO NOTHING`

// SupplyChainImpactSupportsBackfillReadMarkerSQL reads a fill's sweep cursor,
// state, sweep count, and verification cursor with whether it belongs to the
// current sweep (migration 348).
const SupplyChainImpactSupportsBackfillReadMarkerSQL = `
SELECT cursor_scope_id, cursor_generation_id, cursor_fact_id, completed_at IS NOT NULL, sweeps::bigint,
       COALESCE(verify_cursor_scope_id, ''), COALESCE(verify_cursor_generation_id, ''),
       COALESCE(verify_cursor_fact_id, ''), COALESCE(verify_sweep = sweeps, FALSE)
FROM supply_chain_impact_finding_supports_backfill
WHERE marker_name = $1`

// SupplyChainImpactSupportsBackfillAdvanceSQL records a fill's sweep cursor.
const SupplyChainImpactSupportsBackfillAdvanceSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET cursor_scope_id = $2, cursor_generation_id = $3, cursor_fact_id = $4, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL`

// SupplyChainImpactSupportsBackfillRestartSQL moves a fill's sweep cursor
// back to the start after a verification found a gap and drops the
// verification cursor.
const SupplyChainImpactSupportsBackfillRestartSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = '',
    verify_cursor_scope_id = NULL, verify_cursor_generation_id = NULL,
    verify_cursor_fact_id = NULL, verify_sweep = NULL,
    sweeps = sweeps + 1, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL`

// SupplyChainImpactSupportsBackfillVerifyAdvanceSQL records the end of a
// clean verification slice as a fill's verification cursor.
const SupplyChainImpactSupportsBackfillVerifyAdvanceSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET verify_cursor_scope_id = $2, verify_cursor_generation_id = $3, verify_cursor_fact_id = $4,
    verify_sweep = sweeps, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL AND sweeps = $5`

// SupplyChainImpactSupportsBackfillVerifyClearSQL drops a fill's verification
// cursor in its completion transaction, before its completion statement, and
// locks the marker row.
const SupplyChainImpactSupportsBackfillVerifyClearSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET verify_cursor_scope_id = NULL, verify_cursor_generation_id = NULL,
    verify_cursor_fact_id = NULL, verify_sweep = NULL, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL AND sweeps = $2`

// QueryBackfillFactIDs runs a statement that selects one fact_id column.
func QueryBackfillFactIDs(ctx context.Context, tx db.Transaction, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan finding fact to back up: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	return ids, nil
}

// sqlPrefixMatch renders a literal ASCII prefix comparison without SQL LIKE
// wildcards, mirroring Go strings.HasPrefix.
func sqlPrefixMatch(expr, prefix string) string {
	return fmt.Sprintf("LEFT(%s, %d) = '%s'", expr, len(prefix), prefix)
}

// SupplyChainImpactOwnerScopeIDExpr renders the deterministic SQL expression
// deriving owner_scope_id for both supply_chain_impact_finding_supports and
// supply_chain_impact_canonical_winners. Asset scopes attribute to
// themselves; vuln-intel:// rows resolve to
// git-repository-scope:<repository_id> when repository_id is non-empty;
// unresolved rows keep ”. BTRIM + literal LEFT(...) prefix checks mirror
// Go ResolveAssetOwnerScopeID identically.
func SupplyChainImpactOwnerScopeIDExpr(scopeExpr, repoExpr string) string {
	s := "BTRIM(" + scopeExpr + ")"
	r := "BTRIM(" + repoExpr + ")"
	return `CASE` +
		` WHEN ` + sqlPrefixMatch(s, scope.GitRepositoryScopePrefix) +
		` OR ` + sqlPrefixMatch(s, "sbom://") +
		` OR ` + sqlPrefixMatch(s, "sbom_attestation:") +
		` OR ` + sqlPrefixMatch(s, "sbom-attestation:") +
		` OR ` + sqlPrefixMatch(s, "oci_registry") +
		` OR ` + sqlPrefixMatch(s, "oci-registry") +
		` OR ` + sqlPrefixMatch(s, "oci://") +
		` OR ` + sqlPrefixMatch(s, "package_registry") +
		` OR ` + sqlPrefixMatch(s, "package-registry") +
		` OR ` + sqlPrefixMatch(s, "security_alert") +
		` OR ` + sqlPrefixMatch(s, "security-alert") +
		` OR ` + sqlPrefixMatch(s, "scanner-worker:") +
		` OR ` + sqlPrefixMatch(s, "scanner_worker:") +
		` OR ` + sqlPrefixMatch(s, "aws-ssm://") +
		` OR (` + sqlPrefixMatch(s, "image:") + ` AND LEFT(` + s + `, 16) <> 'image://derived/')` +
		` THEN ` + s +
		` WHEN ` + sqlPrefixMatch(s, "vuln-intel://") + ` AND ` + r + ` <> ''` +
		` THEN CASE WHEN ` + sqlPrefixMatch(r, scope.GitRepositoryScopePrefix) + ` THEN ` + r + ` ELSE '` + scope.GitRepositoryScopePrefix + `' || ` + r + ` END` +
		` ELSE '' END`
}

// ScanSupplyChainImpactFact decodes the sixteen columns the payload page
// and the identity function return.
func ScanSupplyChainImpactFact(rows db.Rows) (facts.Envelope, error) {
	envelope, _, err := ScanSizedSupplyChainImpactFact(rows)
	return envelope, err
}

// ScanSizedSupplyChainImpactFact is ScanSupplyChainImpactFact plus the raw
// payload size in bytes, which the evidence budget charges.
func ScanSizedSupplyChainImpactFact(rows db.Rows) (facts.Envelope, int, error) {
	var envelope facts.Envelope
	var sourceSystem, sourceFactKey, sourceURI, sourceRecordID string
	var rawPayload []byte
	if err := rows.Scan(
		&envelope.FactID, &envelope.ScopeID, &envelope.GenerationID,
		&envelope.FactKind, &envelope.StableFactKey, &envelope.SchemaVersion,
		&envelope.CollectorKind, &envelope.FencingToken, &envelope.SourceConfidence,
		&sourceSystem, &sourceFactKey, &sourceURI, &sourceRecordID,
		&envelope.ObservedAt, &envelope.IsTombstone, &rawPayload,
	); err != nil {
		return facts.Envelope{}, 0, err
	}
	decoded, err := payloadstore.UnmarshalFactPayload(rawPayload)
	if err != nil {
		return facts.Envelope{}, 0, err
	}
	envelope.Payload = decoded
	envelope.SourceRef = facts.Ref{
		SourceSystem: sourceSystem,
		ScopeID:      envelope.ScopeID, GenerationID: envelope.GenerationID,
		FactKey: sourceFactKey, SourceURI: sourceURI, SourceRecordID: sourceRecordID,
	}
	return envelope, len(rawPayload), nil
}

// ReducerWorkItemID derives the deterministic reducer work item id for an
// intent: sanitized scope, generation, domain, and entity key parts plus a
// hash suffix over the raw parts.
func ReducerWorkItemID(intent projectorcontract.ReducerIntent[reducercontract.Domain]) string {
	parts := []string{
		intent.ScopeID,
		intent.GenerationID,
		string(intent.Domain),
		intent.EntityKey,
	}
	sanitized := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		part = strings.ReplaceAll(part, ":", "_")
		part = strings.ReplaceAll(part, "/", "_")
		sanitized = append(sanitized, part)
	}
	return "reducer_" + strings.Join(sanitized, "_") + "_" + reducerWorkItemIDHashSuffix(parts)
}

// reducerWorkItemIDHashSuffix returns the first 16 hex chars of SHA-256
// over the raw tuple parts, each framed as an 8-byte big-endian length
// followed by its exact bytes.
func reducerWorkItemIDHashSuffix(parts []string) string {
	hash := sha256.New()
	var frame [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(frame[:], uint64(len(part)))
		_, _ = hash.Write(frame[:])
		_, _ = hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

// DeltaBaseRequest is one legacy cumulative delta whose base full generation
// resolves at its union-base commit.
type DeltaBaseRequest struct {
	ScopeID      string
	GenerationID string
	Commits      deltachain.Commits
}

// DeltaBaseResolution is one request's outcome: the base generation id, or
// the fail-closed refusal when the base is missing, pruned, or unconfirmed.
type DeltaBaseResolution struct {
	BaseID   string
	Refused  *projectorcontract.DeltaBaseMissingError
	ProbeErr error
}

// ResolveDeltaUnionChain resolves the delta chain for one generation over
// database. A nil logger stays silent on the retention-probe debug line.
func ResolveDeltaUnionChain(
	ctx context.Context,
	database db.ExecQueryer,
	logger *slog.Logger,
	scopeID string,
	generationID string,
) (chain []deltachain.Link, target deltachain.Target, wantUnion bool, err error) {
	if database == nil {
		return nil, deltachain.Target{}, false, fmt.Errorf("fact store database is required")
	}
	target, err = deltachain.ReadTarget(ctx, database, scopeID, generationID)
	if err != nil {
		return nil, deltachain.Target{}, false, err
	}
	chain, wantUnion, err = ResolveDeltaChainForTarget(ctx, database, logger, scopeID, generationID, target)
	return chain, target, wantUnion, err
}

// ResolveDeltaChainForTarget resolves the delta lineage for an already-loaded
// target row over database.
func ResolveDeltaChainForTarget(
	ctx context.Context,
	database db.ExecQueryer,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	target deltachain.Target,
) ([]deltachain.Link, bool, error) {
	if !target.NeedsChainResolution() {
		return nil, false, nil
	}
	if !target.DeltaIncremental {
		baseID, err := ResolveDeltaBaseAtCommit(ctx, database, logger, scopeID, generationID, target.Commits)
		if err != nil {
			return nil, false, err
		}
		return []deltachain.Link{
			{GenerationID: baseID, IsDelta: false},
			{GenerationID: generationID, IsDelta: true},
		}, true, nil
	}
	links, refused, _, err := deltachain.Resolve(ctx, database, logger, scopeID, generationID, target.Commits)
	if err != nil {
		return nil, false, err
	}
	if refused != nil {
		return nil, false, refused
	}
	return links, true, nil
}

// ResolveDeltaBaseAtCommit returns the newest projected full generation at
// commits.UnionBase, the base a delta overlays at projection.
func ResolveDeltaBaseAtCommit(ctx context.Context, database db.ExecQueryer, logger *slog.Logger, scopeID, generationID string, commits deltachain.Commits) (string, error) {
	resolved, err := ResolveDeltaBases(ctx, database, logger, []DeltaBaseRequest{{ScopeID: scopeID, GenerationID: generationID, Commits: commits}})
	if err != nil {
		return "", err
	}
	resolution := resolved[scopeID]
	if resolution.Refused != nil {
		return "", resolution.Refused
	}
	return resolution.BaseID, nil
}

// ResolveDeltaBases resolves every request's base by the two-statement rule:
// one base lookup, then one retention probe over the superseded bases.
// Scope ids must be distinct.
func ResolveDeltaBases(ctx context.Context, database db.ExecQueryer, logger *slog.Logger, requests []DeltaBaseRequest) (map[string]DeltaBaseResolution, error) {
	if database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	resolved := make(map[string]DeltaBaseResolution, len(requests))
	if len(requests) == 0 {
		return resolved, nil
	}
	scopeIDs := make([]string, 0, len(requests))
	commitSHAs := make([]string, 0, len(requests))
	for _, request := range requests {
		if _, dup := resolved[request.ScopeID]; dup {
			return nil, fmt.Errorf("resolve delta union base: scope %q requested twice", request.ScopeID)
		}
		resolved[request.ScopeID] = DeltaBaseResolution{}
		scopeIDs = append(scopeIDs, request.ScopeID)
		commitSHAs = append(commitSHAs, request.Commits.UnionBase)
	}
	bases, err := deltachain.ReadBases(ctx, database, scopeIDs, commitSHAs)
	if err != nil {
		return nil, err
	}
	var superseded []DeltaBaseRequest
	for _, request := range requests {
		base := bases[request.ScopeID]
		if base.ID == "" {
			resolved[request.ScopeID] = DeltaBaseResolution{Refused: deltachain.BaseMissing(request.ScopeID, request.GenerationID, request.Commits)}
			continue
		}
		resolved[request.ScopeID] = DeltaBaseResolution{BaseID: base.ID}
		if base.Status == "superseded" {
			superseded = append(superseded, request)
		}
	}
	if len(superseded) == 0 {
		return resolved, nil
	}
	pruned, err := deltaUnionBasesPruned(ctx, database, superseded, resolved)
	for _, request := range superseded {
		if err == nil && !pruned[request.ScopeID] {
			continue
		}
		if err != nil && logger != nil {
			logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(request.ScopeID),
				slog.String("generation_id", request.GenerationID),
				slog.Any("probe_error", err))
		}
		resolved[request.ScopeID] = DeltaBaseResolution{
			Refused:  deltachain.BaseMissing(request.ScopeID, request.GenerationID, request.Commits),
			ProbeErr: err,
		}
	}
	return resolved, nil
}

// deltaUnionBasesPruned reports, by scope id, whether retention recorded any
// prune event for each request's resolved superseded base.
func deltaUnionBasesPruned(
	ctx context.Context,
	database db.ExecQueryer,
	superseded []DeltaBaseRequest,
	resolved map[string]DeltaBaseResolution,
) (map[string]bool, error) {
	scopeHashes := make([]string, 0, len(superseded))
	generationHashes := make([]string, 0, len(superseded))
	scopeByHash := make(map[string]string, len(superseded))
	for _, request := range superseded {
		scopeHash := deltachain.RetentionHashID("scope", request.ScopeID)
		scopeHashes = append(scopeHashes, scopeHash)
		generationHashes = append(generationHashes, deltachain.RetentionHashID("generation", resolved[request.ScopeID].BaseID))
		scopeByHash[scopeHash] = request.ScopeID
	}
	return deltachain.ReadBasesPruned(ctx, database, scopeHashes, generationHashes, scopeByHash)
}

// SupplyChainImpactSupportsContractVersion is the supports contract
// version the marker rows stamp. It is the single definition: the fanout
// supports contract aliases it, so the pin and the fills cannot drift.
const SupplyChainImpactSupportsContractVersion = 1

// AuthorizedImpactFactStoreSeams binds the root FactStore factory and snapshot
// hooks that supply/impact wires into AuthorizedSupplyChainImpactEvidenceLoader
// without introducing an upward import from supply/impact to storage/postgres.
type AuthorizedImpactFactStoreSeams struct {
	FactStoreFactory func(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger, lsnReader db.LSNFencedReader) factload.FactLoader[facts.Envelope]
	WithSnapshot     func(ctx context.Context, store factload.FactLoader[facts.Envelope], run func(factload.FactLoader[facts.Envelope]) error) error
	SnapshotDatabase func(store factload.FactLoader[facts.Envelope]) db.ExecQueryer
}

var authorizedImpactFactStoreSeams AuthorizedImpactFactStoreSeams

// RegisterAuthorizedImpactFactStoreSeams installs the root FactStore seams used
// by supply/impact when wiring AuthorizedSupplyChainImpactEvidenceLoader.
func RegisterAuthorizedImpactFactStoreSeams(seams AuthorizedImpactFactStoreSeams) {
	authorizedImpactFactStoreSeams = seams
}

// GetAuthorizedImpactFactStoreSeams returns the registered root FactStore seams.
func GetAuthorizedImpactFactStoreSeams() AuthorizedImpactFactStoreSeams {
	return authorizedImpactFactStoreSeams
}
