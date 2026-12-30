// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu-sdk/factschema"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// AuthorizedImpactProtectionEngagedQuery probes the singleton policy row.
// It names no other relation so an undefined-table failure unambiguously
// means the authority layout is absent.
const AuthorizedImpactProtectionEngagedQuery = `SELECT 1 FROM eshu_security.role_policy_state WHERE singleton LIMIT 1`

const authorizedImpactProtectionEngagedQuery = AuthorizedImpactProtectionEngagedQuery

// authorizedImpactProtectionEngaged reports whether role policy is
// installed. A missing authority layout (isolated test bootstrap) or an
// empty policy state (pre-onboarding store) both mean protection was never
// onboarded, so the caller keeps the plain static load. Any other error —
// including a connection failure — propagates so the caller surfaces the
// real problem instead of silently downgrading.
func authorizedImpactProtectionEngaged(ctx context.Context, queryer db.Queryer) (bool, error) {
	rows, err := queryer.QueryContext(ctx, authorizedImpactProtectionEngagedQuery)
	if err != nil {
		if isAuthorityLayoutAbsent(err) {
			return false, nil
		}
		return false, fmt.Errorf("read protected policy engagement: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			if isAuthorityLayoutAbsent(err) {
				return false, nil
			}
			return false, fmt.Errorf("read protected policy engagement: %w", err)
		}
		return false, nil
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read protected policy engagement: %w", err)
	}
	return true, nil
}

// isAuthorityLayoutAbsent reports whether err is the authority layout
// itself being absent: either the policy-state relation is missing from an
// otherwise complete schema, or the eshu_security schema never landed
// (isolated test bootstraps skip the database-global authority layout).
// The probe names no other table or schema, so the name checks keep an
// unrelated undefined-table failure from degrading.
func isAuthorityLayoutAbsent(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	if pgErr.Code == "42P01" {
		return strings.Contains(pgErr.Message, "role_policy_state")
	}
	return pgErr.Code == "3F000" && strings.Contains(pgErr.Message, "eshu_security")
}

// AuthorizedSupplyChainImpactEvidenceLoader reads static and target-local
// evidence in one authority-filtered read-only repeatable-read snapshot.
//
// A live engaged-verdict test with seeded public-advisory authority is required
// before engaged protection is enabled on any store. Today the engaged verdict
// is proven through a fake authorized loader (core) and a live engaged load of
// the Go warning (this package); no live test builds an engaged finding from
// registered public advisory authority.
type AuthorizedSupplyChainImpactEvidenceLoader struct {
	database    db.ExecQueryer
	instruments *telemetry.Instruments
	logger      *slog.Logger
	lsnReader   db.LSNFencedReader

	// FactStoreFactory builds the fact loader the static expansions run
	// over. The postgres root wiring sets it; the loader itself stays a
	// leaf and never constructs the root fact store.
	FactStoreFactory func(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger, lsnReader db.LSNFencedReader) factload.FactLoader[facts.Envelope]
	// WithSnapshot runs run inside a fact-store snapshot over store. The
	// postgres root wiring sets it to the root fact store's snapshot run.
	WithSnapshot func(ctx context.Context, store factload.FactLoader[facts.Envelope], run func(factload.FactLoader[facts.Envelope]) error) error
	// SnapshotDatabase returns the database a snapshot loader reads from,
	// or nil when the loader does not expose one.
	SnapshotDatabase func(factload.FactLoader[facts.Envelope]) db.ExecQueryer
}

// goReachabilityScopePrefix prefixes go-reachability scopes; mirrors the
// root package's retirement-scope derivation byte for byte.
const goReachabilityScopePrefix = "go-reachability://"

// appendStaticEvidenceFactID appends the fact IDs envelope stands for in the
// pass's evidence to dst. A plain envelope contributes its own FactID. A
// file-reachability digest contributes the folded file IDs it carries under
// contractsupply.PayloadKeyFileReachabilityDigestFileIDs (#9855 F1): the
// protected writer accepts an evidence fact ID only when the loader listed
// it, so the loader must list the folded file IDs, not the digest's
// synthetic ID. The fold object itself stays in the reach package (storage
// cannot name it); the sorted ID list beside it is the storage-readable
// projection. A digest-shaped payload without a well-typed ID list falls
// back to the FactID rather than dropping evidence silently.
func appendStaticEvidenceFactID(dst []string, envelope facts.Envelope) []string {
	if envelope.FactKind == contractsupply.FactKindFileReachabilityDigest {
		if ids, ok := staticEvidenceFoldedFileIDs(envelope.Payload); ok {
			return append(dst, ids...)
		}
	}
	return append(dst, envelope.FactID)
}

// staticEvidenceFoldedFileIDs reads the folded-file ID list a digest envelope
// carries, reporting false for any other shape (absent key, nil payload, or
// a non-string list).
func staticEvidenceFoldedFileIDs(payload map[string]any) ([]string, bool) {
	if payload == nil {
		return nil, false
	}
	// A missing key reads as a nil value, so one nil check covers absence.
	raw := payload[contractsupply.PayloadKeyFileReachabilityDigestFileIDs]
	if raw == nil {
		return nil, false
	}
	switch ids := raw.(type) {
	case []string:
		if len(ids) == 0 {
			return nil, false
		}
		return ids, true
	case []any:
		if len(ids) == 0 {
			return nil, false
		}
		out := make([]string, 0, len(ids))
		for _, item := range ids {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	default:
		return nil, false
	}
}

// WithLSNFencedReader returns a copy whose disengaged FactStore routes bounded
// heavy supply-chain reads through reader (#11938). Engaged snapshots stay on
// their single outer transaction.
func (l AuthorizedSupplyChainImpactEvidenceLoader) WithLSNFencedReader(
	reader db.LSNFencedReader,
) AuthorizedSupplyChainImpactEvidenceLoader {
	l.lsnReader = reader
	return l
}

// NewAuthorizedSupplyChainImpactEvidenceLoader constructs the protected
// impact loader. A database without a repeatable-read snapshot capability
// cannot produce a complete result and is rejected at wiring time. Its
// FactStore records no metrics and logs nothing; production wiring uses
// NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry.
func NewAuthorizedSupplyChainImpactEvidenceLoader(database db.ExecQueryer) *AuthorizedSupplyChainImpactEvidenceLoader {
	if database == nil {
		return nil
	}
	if _, ok := database.(db.ReadOnlyRepeatableReadBeginner); !ok {
		return nil
	}
	return &AuthorizedSupplyChainImpactEvidenceLoader{database: database}
}

// NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry constructs the
// protected impact loader whose FactStore, on both the disengaged and the
// snapshot path, carries instruments and logger. Without them the manifest
// dependency read's #9586 histograms, its #9991 delta-union counter, and its
// WARN lines stay silent on the impact read (#9991).
func NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *AuthorizedSupplyChainImpactEvidenceLoader {
	loader := NewAuthorizedSupplyChainImpactEvidenceLoader(database)
	if loader == nil {
		return nil
	}
	loader.instruments = instruments
	loader.logger = logger
	return loader
}

// factStore returns the loader's fact loader over its database, carrying
// the loader's instruments and logger through the wired factory.
func (l AuthorizedSupplyChainImpactEvidenceLoader) factStore() (factload.FactLoader[facts.Envelope], error) {
	if l.FactStoreFactory == nil {
		return nil, fmt.Errorf("authorized impact fact store factory is not configured")
	}
	return l.FactStoreFactory(l.database, l.instruments, l.logger, l.lsnReader), nil
}

// ListAuthorizedSupplyChainImpactEvidence expands static input and target
// evidence under one physical snapshot. A missing authority witness reports
// incomplete coverage and never permits a complete-set write or retraction.
func (l AuthorizedSupplyChainImpactEvidenceLoader) ListAuthorizedSupplyChainImpactEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
	static facts.AuthorizedStaticSupplyChainImpactExpansion,
) (facts.AuthorizedSupplyChainImpactLoad, error) {
	if l.database == nil || static == nil {
		return facts.AuthorizedSupplyChainImpactLoad{}, fmt.Errorf("authorized impact snapshot dependencies are required")
	}
	if intent.ScopeID == "" || intent.GenerationID == "" || intent.Domain != reducercontract.DomainSupplyChainImpact {
		return facts.AuthorizedSupplyChainImpactLoad{}, fmt.Errorf("authorized impact intent boundary is invalid")
	}
	var loaded facts.AuthorizedSupplyChainImpactLoad
	expandDisengaged := func() error {
		// Protection was never onboarded here: advisory gating and
		// target publication are not in use, so the static expansion
		// runs over the plain store, byte-identical to the unwired
		// path. It MUST NOT run over the snapshot clone: the clone's
		// static predicate strips vulnerability.cve/affected_package
		// from scope loads and its advisory bridge errors without
		// scan receipt authority, so routing the disengaged expansion
		// through it starves every finding on a scope with no
		// installed authority to filter by. The writer never sees a
		// protected set it cannot authorize.
		store, err := l.factStore()
		if err != nil {
			return err
		}
		staticLoad, err := static(ctx, store, nil)
		if err != nil {
			return fmt.Errorf("expand authorized static impact evidence: %w", err)
		}
		loaded.StaticEnvelopes = CloneAuthorizedImpactEnvelopes(staticLoad.Envelopes)
		loaded.SuppressionEnvelopes = CloneAuthorizedImpactEnvelopes(staticLoad.SuppressionEnvelopes)
		for _, envelope := range staticLoad.Envelopes {
			loaded.StaticNonAdvisoryEvidenceFactIDs = appendStaticEvidenceFactID(loaded.StaticNonAdvisoryEvidenceFactIDs, envelope)
		}
		loaded.Complete = true
		return nil
	}
	// Probe engagement before opening the authority snapshot. Probing
	// inside would poison the snapshot transaction on scopes whose
	// authority layout is absent: a failed statement aborts the whole
	// Postgres transaction, and the snapshot commit then reports a
	// rollback for a read that was supposed to stay disengaged.
	engaged, err := authorizedImpactProtectionEngaged(ctx, l.database)
	if err != nil {
		return facts.AuthorizedSupplyChainImpactLoad{}, err
	}
	if !engaged {
		if err := expandDisengaged(); err != nil {
			return facts.AuthorizedSupplyChainImpactLoad{}, err
		}
		return loaded, nil
	}
	store, err := l.factStore()
	if err != nil {
		return facts.AuthorizedSupplyChainImpactLoad{}, err
	}
	if l.WithSnapshot == nil || l.SnapshotDatabase == nil {
		return facts.AuthorizedSupplyChainImpactLoad{}, fmt.Errorf("authorized impact snapshot fact store is unavailable")
	}
	err = l.WithSnapshot(ctx, store, func(factLoader factload.FactLoader[facts.Envelope]) error {
		snapshotDatabase := l.SnapshotDatabase(factLoader)
		if snapshotDatabase == nil {
			return fmt.Errorf("authorized impact snapshot fact store is unavailable")
		}
		engaged, err := authorizedImpactProtectionEngaged(ctx, snapshotDatabase)
		if err != nil {
			return err
		}
		if !engaged {
			// Defense in depth for authority revoked between the probe
			// above and the snapshot: same plain-store expansion.
			return expandDisengaged()
		}
		public, advisoryReason, err := loadCurrentAuthorizedPublicAdvisories(ctx, snapshotDatabase)
		if err != nil {
			return err
		}
		staticLoad, err := static(ctx, factLoader, CloneAuthorizedImpactEnvelopes(public.facts))
		if err != nil {
			return fmt.Errorf("expand authorized static impact evidence: %w", err)
		}
		loaded.StaticEnvelopes = CloneAuthorizedImpactEnvelopes(staticLoad.Envelopes)
		loaded.SuppressionEnvelopes = CloneAuthorizedImpactEnvelopes(staticLoad.SuppressionEnvelopes)
		loaded.StaticAdvisoryEvidence = append(loaded.StaticAdvisoryEvidence, public.staticEvidence...)
		advisoryFacts := make(map[string]struct{}, len(public.staticEvidence))
		for _, evidence := range public.staticEvidence {
			advisoryFacts[evidence.EvidenceFactID] = struct{}{}
		}
		for _, envelope := range staticLoad.Envelopes {
			if _, trustedPublic := advisoryFacts[envelope.FactID]; trustedPublic {
				continue
			}
			if authorizedImpactAdvisoryKind(envelope.FactKind) || staticEnvelopeNeedsScanReceipt(envelope) {
				loaded.CoverageReason = "policy_unavailable"
				return nil
			}
			loaded.StaticNonAdvisoryEvidenceFactIDs = appendStaticEvidenceFactID(loaded.StaticNonAdvisoryEvidenceFactIDs, envelope)
		}
		if !staticLoad.Complete {
			loaded.CoverageReason = boundedAuthorizedImpactLoaderReason(staticLoad.CoverageReason)
			return nil
		}
		if advisoryReason != "" {
			loaded.CoverageReason = boundedAuthorizedImpactLoaderReason(advisoryReason)
			return nil
		}
		targets, publications, reason, err := loadCurrentAuthorizedImpactTargets(ctx, snapshotDatabase, intent, public)
		if err != nil {
			return err
		}
		loaded.Targets, loaded.ScanPublications = targets, publications
		loaded.CoverageReason = reason
		loaded.Complete = reason == ""
		loaded.ProtectionEngaged = true
		return nil
	})
	if err != nil {
		return facts.AuthorizedSupplyChainImpactLoad{}, err
	}
	return loaded, nil
}

// CloneAuthorizedImpactEnvelopes deep-copies envelopes so snapshot staging can rewrite them safely.
func CloneAuthorizedImpactEnvelopes(input []facts.Envelope) []facts.Envelope {
	cloned := make([]facts.Envelope, len(input))
	for i := range input {
		cloned[i] = input[i].Clone()
	}
	return cloned
}

func boundedAuthorizedImpactLoaderReason(reason string) string {
	switch reason {
	case "source_unavailable", "authority_revoked", "partial_snapshot", "cardinality_limit", "policy_unavailable":
		return reason
	default:
		return "policy_unavailable"
	}
}

func authorizedImpactAdvisoryKind(kind string) bool {
	switch kind {
	case chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedPackageFactKind,
		chain.VulnerabilityAffectedProductFactKind, chain.VulnerabilityEPSSScoreFactKind,
		chain.VulnerabilityKnownExploitedFactKind:
		return true
	default:
		return false
	}
}

func targetOnlyImpactFactKind(kind string) bool {
	switch kind {
	case chain.VulnerabilityOSPackageFactKind, chain.VulnerabilityWarningFactKind,
		facts.ScannerWorkerAnalysisFactKind, facts.ScannerWorkerWarningFactKind:
		return true
	default:
		return false
	}
}

// goReachabilityWarningAnalyzer is the analyzer value of a scanner warning that
// speaks for a govulncheck scan (core.goReachabilityWarningAnalyzer). The warning
// kind is shared with the image analyzers, whose output is target-only.
const goReachabilityWarningAnalyzer = "go_reachability"

// staticEnvelopeNeedsScanReceipt reports whether a fact the static impact load
// returned is target-only evidence: the engaged loader fails the pass closed on
// it, because only a scan result receipt can authenticate it. The caller has
// already trusted the public advisory facts.
//
// A go_reachability warning in a go-reachability scope is the exception: it comes
// from the same scanner as the module evidence and call reachability that pass as
// static non-advisory evidence, and it says that scan did not finish. Failing the
// pass on it while accepting the scan's call verdicts is incoherent, and dropping
// it would let a not_called verdict stand for a failed scan. The scope and
// analyzer decide, not the kind alone, so an image-analyzer warning, or a Go
// warning outside a go-reachability scope, still fails closed.
func staticEnvelopeNeedsScanReceipt(envelope facts.Envelope) bool {
	if !targetOnlyImpactFactKind(envelope.FactKind) {
		return false
	}
	return !goReachabilityScanWarning(envelope)
}

// goReachabilityScanWarning reports whether envelope is a live go_reachability
// scanner warning stored in a go-reachability scope with a canonical repository
// id. A tombstoned warning is not: the static reads never return one, and a
// retracted warning must not be accepted as evidence.
func goReachabilityScanWarning(envelope facts.Envelope) bool {
	if envelope.FactKind != facts.ScannerWorkerWarningFactKind || envelope.IsTombstone {
		return false
	}
	repositoryID, ok := strings.CutPrefix(envelope.ScopeID, goReachabilityScopePrefix)
	if !ok || !pgshared.CanonicalGoRepositoryIDPattern.MatchString(repositoryID) {
		return false
	}
	// A warning that does not decode (a missing required field) is not trusted
	// evidence: it fails closed and needs a scan receipt like any other.
	warning, err := factschema.DecodeScannerWorkerWarning(factenvelope.FactSchemaFromInternal(envelope))
	if err != nil {
		return false
	}
	return warning.Analyzer == goReachabilityWarningAnalyzer
}
