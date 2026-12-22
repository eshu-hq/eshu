// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/vulnsource"
)

// supplyChainImpactReadinessFreshnessWindow is the window a stored fresh
// source state or snapshot keeps its label at read time. It is the writers'
// window, vulnsource.DefaultFreshnessWindow, so reader and writer cannot drift
// (#9423). OSV, NVD, CISA KEV, and FIRST EPSS all use it; no production
// writer overrides it per source or per instance.
const supplyChainImpactReadinessFreshnessWindow = vulnsource.DefaultFreshnessWindow

// ReadinessQueryer is the minimal Postgres surface PostgresReadinessStore
// needs; *sql.DB satisfies it.
type ReadinessQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// readinessTransactionStarter begins the one read-only snapshot used to
// resolve readiness targets and count their evidence. It is optional so
// narrow queryer doubles can continue to exercise the row decoder.
type readinessTransactionStarter interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

// PostgresReadinessStore reads bounded source-fact counts and
// freshness per evidence family from the active fact-record snapshot. It never
// invents findings or duplicates reducer matching: it only reports counts and
// observed-at timestamps the API handler classifies into a readiness state.
type PostgresReadinessStore struct {
	DB              ReadinessQueryer
	reader          db.ReadStore
	FreshnessWindow time.Duration
}

// NewPostgresReadinessStore creates a Postgres-backed
// readiness store with the default 14-day freshness window.
func NewPostgresReadinessStore(
	db ReadinessQueryer,
) PostgresReadinessStore {
	return PostgresReadinessStore{
		DB:              db,
		FreshnessWindow: supplyChainImpactReadinessFreshnessWindow,
	}
}

// NewPostgresReadinessStoreWithReadStore reads one fenced, repeatable-read
// snapshot through a query-only port.
func NewPostgresReadinessStoreWithReadStore(reader db.ReadStore) PostgresReadinessStore {
	return PostgresReadinessStore{reader: reader, FreshnessWindow: supplyChainImpactReadinessFreshnessWindow}
}

type readinessSQLQueryer struct {
	database ReadinessQueryer
}

func (q readinessSQLQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.database.QueryContext(ctx, query, args...)
}

// ReadSupplyChainImpactReadiness returns one snapshot of evidence-family
// counts, latest observation, and freshness for the bounded readiness query.
//
// The store requires a fact-anchored scope (CVE, package, repository, subject
// digest, or image reference). Advisory narrows source-advisory rows only when
// one of those anchors is present. Derived scanner filters such as workload,
// service, environment, ecosystem, severity, or impact_status are echoed in the
// target scope but do not open a source-fact scan by themselves, because source
// facts do not carry those reducer-owned attributes.
func (s PostgresReadinessStore) ReadSupplyChainImpactReadiness(
	ctx context.Context,
	query ReadinessQuery,
) (packet.ReadinessSnapshot, error) {
	if s.DB == nil && s.reader == nil {
		return packet.ReadinessSnapshot{}, fmt.Errorf("supply chain impact readiness database is required")
	}
	if !query.hasFactAnchor() {
		return packet.ReadinessSnapshot{}, nil
	}
	var database db.Queryer
	var commit func() error
	if s.reader != nil {
		transaction, err := s.reader.BeginReadOnlySnapshot(ctx)
		if err != nil {
			return packet.ReadinessSnapshot{}, fmt.Errorf("begin supply chain impact readiness snapshot: %w", err)
		}
		defer func() { _ = transaction.Rollback() }()
		if err := setJITOff(ctx, transaction); err != nil {
			return packet.ReadinessSnapshot{}, err
		}
		database = transaction
		commit = transaction.Commit
	} else {
		database = readinessSQLQueryer{database: s.DB}
		starter, canStartTransaction := s.DB.(readinessTransactionStarter)
		if query.needsTargetResolution() && !canStartTransaction {
			return packet.ReadinessSnapshot{}, fmt.Errorf("supply chain impact readiness target resolution requires a repeatable-read transaction")
		}
		if canStartTransaction {
			transaction, err := starter.BeginTx(ctx, &sql.TxOptions{
				Isolation: sql.LevelRepeatableRead,
				ReadOnly:  true,
			})
			if err != nil {
				return packet.ReadinessSnapshot{}, fmt.Errorf("begin supply chain impact readiness snapshot: %w", err)
			}
			defer func() { _ = transaction.Rollback() }()
			if err := setJITOff(ctx, legacyAggregateQueryer{database: transaction}); err != nil {
				return packet.ReadinessSnapshot{}, err
			}
			database = readinessSQLQueryer{database: transaction}
			commit = transaction.Commit
		}
	}

	target := readinessTarget{}
	protected := true
	probedProtected := false
	if query.needsTargetResolution() {
		if query.usesPackageConsumptionKeys() {
			ready, err := packageManifestConsumptionKeysReady(ctx, database)
			if err != nil {
				return packet.ReadinessSnapshot{}, err
			}
			if !ready {
				return packet.ReadinessSnapshot{}, ErrReadinessConsumptionKeysNotReady
			}
		}
		if query.hasImageAnchor() {
			protected = readinessAuthorityLayoutProtected(ctx, database)
			probedProtected = true
		}
		var err error
		target, err = resolveReadinessTarget(ctx, database, query, protected)
		if err != nil {
			return packet.ReadinessSnapshot{}, err
		}
		if query.usesPackageConsumptionKeys() {
			if err = validateReadinessTargetKeyOwners(ctx, database, target); err != nil {
				return packet.ReadinessSnapshot{}, err
			}
		}
	}
	if !probedProtected {
		protected = readinessAuthorityLayoutProtected(ctx, database)
	}

	snapshot, err := s.readSupplyChainImpactReadinessWithProtection(ctx, database, query, target, protected)
	if err != nil {
		return packet.ReadinessSnapshot{}, err
	}
	if commit != nil {
		if err := commit(); err != nil {
			return packet.ReadinessSnapshot{}, fmt.Errorf("commit supply chain impact readiness snapshot: %w", err)
		}
	}
	return snapshot, nil
}

// readinessQueryArguments returns the ListReadinessQuery parameters in
// placeholder order ($1..$25) for one request and its resolved target.
func readinessQueryArguments(query ReadinessQuery, target readinessTarget, freshnessCutoff time.Time) []any {
	targetEcosystems, targetPackageNames, targetPackageIDs, targetResolved := readinessTargetArguments(target, query)
	aliasSpellings, aliasCanonicals, aliasDerivation := readinessEcosystemAliases()
	return []any{
		array.Of(vulnerabilityAdvisoryFactKinds),
		array.Of(vulnerabilityExploitabilityFactKinds),
		array.Of(packageConsumptionCorrelationFactKinds),
		array.Of(packageRegistryFactKinds),
		array.Of(sbomComponentFactKinds),
		array.Of(sbomAttestationFactKinds),
		array.Of(containerImageIdentityFactKinds),
		array.Of(vulnerabilitySourceSnapshotFactKinds),
		query.CVEID,
		query.PackageID,
		query.RepositoryID,
		query.SubjectDigest,
		query.AdvisoryID,
		query.ImageRef,
		array.Of(vulnerabilityOSPackageFactKinds),
		array.Of(scannerWorkerAnalysisFactKinds),
		array.Of(targetEcosystems),
		array.Of(targetPackageNames),
		array.Of(targetPackageIDs),
		targetResolved,
		array.Of(readinessTargetKeyPackageIDs(target)),
		freshnessCutoff,
		array.Of(aliasSpellings),
		array.Of(aliasCanonicals),
		array.Of(aliasDerivation),
	}
}

func (q ReadinessQuery) needsTargetResolution() bool {
	return strings.TrimSpace(q.CVEID) != "" ||
		strings.TrimSpace(q.PackageID) != "" ||
		strings.TrimSpace(q.SubjectDigest) != "" ||
		strings.TrimSpace(q.ImageRef) != ""
}

func (q ReadinessQuery) hasImageAnchor() bool {
	return strings.TrimSpace(q.SubjectDigest) != "" ||
		strings.TrimSpace(q.ImageRef) != ""
}

func (q ReadinessQuery) usesPackageConsumptionKeys() bool {
	return q.CVEID != "" || q.PackageID != "" || q.RepositoryID != ""
}

func readinessAuthorityLayoutProtected(ctx context.Context, database db.Queryer) bool {
	// Without the full authority objects there is no authority to
	// filter by: read the legacy statement, byte-identical to the
	// pre-protection read. The probe checks the global role-policy
	// layout plus the schema-visible 241a claim columns (isolated test
	// schemas skip every public-only migration, so a globally
	// installed layout alone must still fall back) and is poison-free
	// (to_regclass never errors on a missing relation), so it runs
	// inside the snapshot. A probe failure means the layout could not
	// be observed, so the read stays on the protected statement and
	// fails closed at the main query instead of silently downgrading.
	protected := true
	if present, err := readinessAuthorityLayoutPresent(ctx, database); err == nil {
		protected = present
	}
	return protected
}

func (s PostgresReadinessStore) readSupplyChainImpactReadinessWithProtection(
	ctx context.Context,
	database db.Queryer,
	query ReadinessQuery,
	target readinessTarget,
	protected bool,
) (packet.ReadinessSnapshot, error) {
	window := s.FreshnessWindow
	if window <= 0 {
		window = supplyChainImpactReadinessFreshnessWindow
	}
	freshnessCutoff := time.Now().UTC().Add(-window)
	statement := listCurrentReadinessQuery
	args := readinessQueryArguments(query, target, freshnessCutoff)
	if !protected {
		statement = ListReadinessQuery
	} else {
		args = append(args, supplyChainImpactCallerAuthorizationArgs(ctx)...)
	}
	rows, err := database.QueryContext(ctx, statement, args...)
	if err != nil {
		return packet.ReadinessSnapshot{}, fmt.Errorf("read supply chain impact readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()

	families := make(map[string]packet.EvidenceFamily, len(supplyChainImpactReadinessFamilies))
	var targetIncomplete bool
	var incompleteReasons []string
	var sourceSnapshots []packet.SourceSnapshot
	var sourceStates []packet.SourceState
	var unsupportedTargets []packet.UnsupportedTarget

	for rows.Next() {
		var family string
		var factCount int
		var latest sql.NullTime
		var incompleteFlag sql.NullBool
		var reasons array.StringArray
		var sourceSnapshotsJSON sql.NullString
		var sourceStatesJSON sql.NullString
		var unsupportedTargetsJSON sql.NullString
		if err := rows.Scan(&family, &factCount, &latest, &incompleteFlag, &reasons, &sourceSnapshotsJSON, &sourceStatesJSON, &unsupportedTargetsJSON); err != nil {
			return packet.ReadinessSnapshot{}, fmt.Errorf("scan supply chain impact readiness row: %w", err)
		}
		if family == sourceSnapshotFamilyMarker {
			if incompleteFlag.Valid && incompleteFlag.Bool {
				targetIncomplete = true
				incompleteReasons = append(incompleteReasons, reasons...)
			}
			decodedSnapshots, err := decodeSourceSnapshots(sourceSnapshotsJSON)
			if err != nil {
				return packet.ReadinessSnapshot{}, err
			}
			sourceSnapshots = append(sourceSnapshots, packet.AgeSourceSnapshots(decodedSnapshots, freshnessCutoff)...)
			continue
		}
		if family == sourceStateInvalidMarker {
			if incompleteFlag.Valid && incompleteFlag.Bool {
				return packet.ReadinessSnapshot{}, ErrReadinessSourceTargetsMalformed
			}
			continue
		}
		if family == sourceStateOverflowMarker {
			if incompleteFlag.Valid && incompleteFlag.Bool {
				return packet.ReadinessSnapshot{}, ErrReadinessSourceTargetsOverflow
			}
			continue
		}
		if family == sourceStateFamilyMarker {
			decodedStates, err := packet.DecodeSourceStates(sourceStatesJSON)
			if err != nil {
				return packet.ReadinessSnapshot{}, err
			}
			if incompleteFlag.Valid && incompleteFlag.Bool {
				targetIncomplete = true
				incompleteReasons = append(incompleteReasons, reasons...)
			} else if packet.SourceStatesSkipped(decodedStates) {
				// A skipped aggregate never marks the family incomplete, but
				// its osv:skipped:<reason> entries still name the terminal
				// verdict the envelope reports.
				incompleteReasons = append(incompleteReasons, reasons...)
			}
			sourceStates = append(sourceStates, packet.AgeSourceStates(decodedStates, freshnessCutoff)...)
			continue
		}
		if family == unsupportedTargetFamilyMarker {
			decodedTargets, err := decodeUnsupportedTargets(unsupportedTargetsJSON)
			if err != nil {
				return packet.ReadinessSnapshot{}, err
			}
			unsupportedTargets = append(unsupportedTargets, decodedTargets...)
			continue
		}
		existing, ok := families[family]
		if !ok {
			existing = packet.EvidenceFamily{Family: family}
		}
		existing.FactCount += factCount
		if latest.Valid {
			latestUTC := latest.Time.UTC()
			if existing.LatestObservedAt == "" || latestUTC.Format(time.RFC3339) > existing.LatestObservedAt {
				existing.LatestObservedAt = latestUTC.Format(time.RFC3339)
				if latestUTC.After(freshnessCutoff) {
					existing.Freshness = packet.FreshnessLabelFresh
				} else {
					existing.Freshness = packet.FreshnessLabelStale
				}
			}
		}
		families[family] = existing
	}
	if err := rows.Err(); err != nil {
		return packet.ReadinessSnapshot{}, fmt.Errorf("read supply chain impact readiness: %w", err)
	}

	// A hint-skipped fetch leaves the active facts old, so freshness for the
	// advisory families and the NVD snapshot comes from the source state's last
	// successful fetch (#9694).
	packet.FreshenFamiliesFromFetch(families, sourceStates)
	sourceSnapshots = packet.FreshenSnapshotsFromFetch(sourceSnapshots, sourceStates)

	sources := make([]packet.EvidenceFamily, 0, len(families))
	for _, family := range supplyChainImpactReadinessFamilies {
		entry, ok := families[family]
		if !ok {
			continue
		}
		if entry.FactCount == 0 {
			continue
		}
		if entry.Freshness == "" {
			entry.Freshness = packet.FreshnessLabelUnknown
		}
		sources = append(sources, entry)
	}

	return packet.ReadinessSnapshot{
		EvidenceSources:    sources,
		SourceSnapshots:    sourceSnapshots,
		SourceStates:       sourceStates,
		UnsupportedTargets: unsupportedTargets,
		TargetIncomplete:   targetIncomplete,
		IncompleteReasons:  packet.UniqueSortedReadinessStrings(incompleteReasons),
	}, nil
}

// Deterministic fail-closed readiness causes. Each one turns a readiness read
// into readiness_unavailable until an operator fixes configuration or the
// consumption-key backfill finishes, so handlers log the cause by class.
var (
	// ErrReadinessSourceTargetsMalformed reports an enabled vulnerability
	// intelligence instance whose configured targets are malformed or repeat
	// a scope ID; no target can be trusted to certify coverage.
	ErrReadinessSourceTargetsMalformed = errors.New("vulnerability source readiness has malformed active target configuration")
	// ErrReadinessSourceTargetsOverflow reports more than 200 relevant
	// configured or derived source targets; a truncated read is refused.
	ErrReadinessSourceTargetsOverflow = errors.New("vulnerability source readiness exceeds 200 relevant targets")
	// ErrReadinessConsumptionKeysNotReady reports that the package manifest
	// consumption-key backfill has not completed, so targets cannot resolve.
	ErrReadinessConsumptionKeysNotReady = errors.New("package manifest consumption keys are not ready")
)

// Closed-set readiness_unavailable_cause values for operator logs.
const (
	ReadinessUnavailableCauseTargetsMalformed = "source_targets_malformed"
	ReadinessUnavailableCauseTargetsOverflow  = "source_targets_overflow"
	ReadinessUnavailableCauseConsumptionKeys  = "consumption_keys_not_ready"
	ReadinessUnavailableCauseQueryError       = "query_error"
)

// ReadinessUnavailableCause classifies a readiness read error into a bounded
// cause class. It returns an empty string for a nil error and query_error for
// any transient or unrecognized failure.
func ReadinessUnavailableCause(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrReadinessSourceTargetsMalformed):
		return ReadinessUnavailableCauseTargetsMalformed
	case errors.Is(err, ErrReadinessSourceTargetsOverflow):
		return ReadinessUnavailableCauseTargetsOverflow
	case errors.Is(err, ErrReadinessConsumptionKeysNotReady):
		return ReadinessUnavailableCauseConsumptionKeys
	default:
		return ReadinessUnavailableCauseQueryError
	}
}
