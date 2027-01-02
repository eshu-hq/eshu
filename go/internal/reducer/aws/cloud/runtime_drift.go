// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// AWSDriftSnapshotLoader reads the ARN snapshot of one AWS scope
// generation: one payload identity per ARN plus the input fingerprint over
// the snapshot. The Postgres evidence loader implements it against the
// same payload-hash expression the reopen listing fingerprints, so the
// recorded value matches the listing's recomputation for identical input.
type AWSDriftSnapshotLoader interface {
	LoadAWSDriftARNSnapshot(
		ctx context.Context,
		scopeID string,
		generationID string,
	) (reducercontract.AWSDriftReopenSnapshot, error)
}

// AWSCloudRuntimeDriftEvidenceLoader supplies the joined AWS cloud,
// Terraform-state, and Terraform-config rows classified by the
// aws_cloud_runtime_drift rule pack.
type AWSCloudRuntimeDriftEvidenceLoader interface {
	// LoadAWSCloudRuntimeDriftEvidence returns one row per ARN in the AWS
	// runtime scope. Implementations must keep the join bounded to the supplied
	// scope generation and active IaC/state facts for matching ARNs.
	LoadAWSCloudRuntimeDriftEvidence(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]cloudruntime.AddressedRow, error)
}

// AWSCloudRuntimeDriftFindingWriter publishes admitted AWS runtime drift
// candidates into the durable canonical truth surface.
type AWSCloudRuntimeDriftFindingWriter interface {
	// WriteAWSCloudRuntimeDriftFindings persists the admitted candidates. The
	// writer must be idempotent by candidate identity so reducer retries do not
	// duplicate findings.
	WriteAWSCloudRuntimeDriftFindings(
		ctx context.Context,
		write AWSCloudRuntimeDriftWrite,
	) (AWSCloudRuntimeDriftWriteResult, error)
}

// AWSCloudRuntimeDriftWrite is the durable publication request for one AWS
// runtime drift reducer intent.
type AWSCloudRuntimeDriftWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Candidates   []model.Candidate
	Summary      cloudruntime.Summary
	// EvidenceAsOf is the moment this write's evidence was read, captured
	// BEFORE the evidence load in Handle (see AWSCloudRuntimeDriftHandler.Handle).
	// Used only for the writer's own required-field guard and as an audit
	// timestamp; it no longer drives the fencing token (#5875 P1 moved that to
	// FencingToken below).
	EvidenceAsOf time.Time
	// FencingToken is the database-issued, cross-worker-ordering value the
	// admission check and fact_records rows are stamped with (#5848, #5875
	// P1). Populated by AWSCloudRuntimeDriftHandler.Handle from
	// AWSCloudRuntimeDriftFencingTokenIssuer, called at the SAME point
	// EvidenceAsOf used to drive the token from: right before the evidence
	// load, so a worker that stalled inside a slow cross-scope load still
	// carries the token value that correctly reflects "evidence read before
	// the stall", not one that could be pushed later by the stall itself. See
	// awsCloudRuntimeDriftFencingToken's doc comment
	// (aws_cloud_runtime_drift_admission.go) for why this must be a
	// database-issued value, not the reducer host's wall clock.
	FencingToken int64
	// EvaluatedARNs is every ARN this pass's evidence load covered, whether or
	// not it produced an admitted candidate. The generation-authoritative
	// retire uses it to bound which prior findings it may remove: an ARN
	// outside this set is left untouched regardless of its fact_id.
	EvaluatedARNs []string
}

// AWSCloudRuntimeDriftWriteResult summarizes durable AWS runtime drift
// publication.
type AWSCloudRuntimeDriftWriteResult struct {
	CanonicalIDs    []string
	CanonicalWrites int
	// Retired counts the stale findings the generation-authoritative retire
	// removed for a reclassified or converged ARN (#5848).
	Retired         int
	EvidenceSummary string
}

// AWSCloudRuntimeDriftHandler evaluates AWS runtime drift evidence and
// publishes admitted orphan/unmanaged findings as durable reducer facts.
type AWSCloudRuntimeDriftHandler struct {
	EvidenceLoader AWSCloudRuntimeDriftEvidenceLoader
	Writer         AWSCloudRuntimeDriftFindingWriter
	Instruments    *telemetry.Instruments
	Logger         *slog.Logger
	// ReadinessChecker reports whether a Terraform state_snapshot scope is still
	// mid-ingestion, so Handle can defer a not-yet-final orphaned_cloud_resource
	// classification instead of writing it as a durable verdict (#5848,
	// #5837's root cause). Nil disables the gate: Handle always writes its
	// best-available classification, matching pre-#5848 behavior.
	ReadinessChecker AWSCloudRuntimeDriftReadinessChecker
	// ReadinessWaits is the (scope, domain) readiness-wait ledger that
	// anchors the state-pending defer's elapsed-time bound across
	// superseding generations (#6814). Nil keeps the pre-ledger per-row
	// bound: the claimed row's own repair-cycle anchor.
	ReadinessWaits scope.ReadinessWaitLedger
	// FencingTokenIssuer supplies the database-issued, cross-worker-ordering
	// fencing token (#5875 P1). Required, like EvidenceLoader and Writer: a
	// nil issuer is a hard Handle() error, never a silent fallback to the
	// host clock -- see AWSCloudRuntimeDriftWrite.FencingToken and
	// awsCloudRuntimeDriftFencingToken's doc comment
	// (aws_cloud_runtime_drift_admission.go) for why a wall-clock fallback
	// would silently reintroduce the exact clock-skew vulnerability this gate
	// exists to close.
	FencingTokenIssuer AWSCloudRuntimeDriftFencingTokenIssuer
	// Now supplies the evidence-read watermark. Left nil it falls back to the
	// process clock; tests inject a deterministic one. See
	// AWSCloudRuntimeDriftWrite.EvidenceAsOf.
	Now func() time.Time
	// SnapshotLoader reads the ARN snapshot of the generation the run just
	// classified, for the reopen fingerprint record below. Nil disables
	// recording: the run still succeeds, and the next maintenance pass
	// re-opens the item (absence re-opens, #10878 decision 4).
	SnapshotLoader AWSDriftSnapshotLoader
	// ReopenFingerprintRecorder stores the ARN snapshot after the durable
	// write, fenced on the run's exact claim (#10878). Nil disables
	// recording, with the same reopen-on-next-pass consequence.
	ReopenFingerprintRecorder reducercontract.AWSDriftReopenFingerprintRecorder
	// IncrementalPlan narrows one run to its change signal (#10878, first
	// domain). Nil keeps the full-generation behavior. A delta plan
	// classifies only the diff's ARNs and bounds EvaluatedARNs to the
	// diff, so the generation-authoritative retire retracts removed ARNs
	// without touching untouched ones (never widened, per the
	// delta-generation dead-letter rule). A skip plan short-circuits in
	// Handle: it returns a succeeded empty result without loading
	// evidence. Tests set this field directly to pin handler behavior
	// under a fixed plan; production leaves it nil and sets
	// IncrementalPlanSource, which builds the plan per run.
	IncrementalPlan *AWSDriftIncrementalPlan
	// IncrementalPlanSource builds the run's plan inside Handle from the
	// previously recorded snapshot, the fresh load, and the audit clock
	// (#10878). Nil keeps the static IncrementalPlan (or full behavior
	// when that is nil too). Production wires AWSDriftIncrementalPlanner
	// here; a source error fails open to a counted full run.
	IncrementalPlanSource AWSDriftIncrementalPlanSource
	// EvidenceCache shares one evidence load per input version across
	// concurrent workers on the same generation. Nil loads directly.
	// Production wires one shared cache; the run's fresh snapshot
	// fingerprint keys the shared load, so a moved version reloads
	// rather than risk a stale set.
	EvidenceCache *AWSDriftEvidenceCache
}

// Handle executes one AWS runtime drift publication intent.
func (h AWSCloudRuntimeDriftHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainAWSCloudRuntimeDrift {
		return reducercontract.Result{}, fmt.Errorf(
			"aws_cloud_runtime_drift handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.EvidenceLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("aws cloud runtime drift evidence loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("aws cloud runtime drift writer is required")
	}
	if h.FencingTokenIssuer == nil {
		return reducercontract.Result{}, fmt.Errorf("aws cloud runtime drift fencing token issuer is required")
	}

	// Read the fencing watermark BEFORE the evidence load, not after. It must
	// express "how fresh is the world this pass looked at", excluding however
	// long the load, classification, and admission then took (#5848; mirrors
	// containerImageIdentityEvidenceAsOf, #5847).
	evidenceAsOf := factwrite.Now(h.Now)

	// Issue the cross-worker fencing token at the SAME point evidenceAsOf was
	// captured -- before the evidence load, not at write-commit time (#5875
	// P1). This must stay a database-issued value, immune to any individual
	// reducer host's clock; see awsCloudRuntimeDriftFencingToken's doc
	// comment (aws_cloud_runtime_drift_admission.go) for why capturing it
	// here (evidence-read time) rather than in the writer (write-commit time)
	// is load-bearing, not a style choice: a write-time token would order by
	// commit order instead of evidence recency, silently reintroducing the
	// original #5848 bug while fixing this one.
	fencingToken, err := h.FencingTokenIssuer.NextAWSCloudRuntimeDriftFencingToken(ctx)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("issue aws cloud runtime drift fencing token: %w", err)
	}

	// Check readiness BEFORE loading evidence, not after (#5875 P1). See
	// checkAWSCloudRuntimeDriftReadinessBeforeLoad's doc comment for the
	// TOCTOU this ordering closes: a state_snapshot activation landing
	// between a POST-load readiness check and the evidence snapshot it would
	// have checked against could make a stale orphaned_cloud_resource verdict
	// look "ready" to write. The actual defer decision (shouldDeferForLoadedEvidence)
	// runs after classification, combining this pre-load signal with whether
	// the freshly loaded evidence actually contains an orphaned candidate.
	readinessSignal, err := h.checkAWSCloudRuntimeDriftReadinessBeforeLoadWithLedger(ctx, intent, evidenceAsOf)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("check aws cloud runtime drift state readiness: %w", err)
	}

	plan, freshSnapshot, hasFresh := h.resolveIncrementalPlan(ctx, intent, evidenceAsOf)
	if plan != nil && plan.Mode == AWSDriftIncrementalModeSkip {
		h.recordIncrementalSkip(ctx, plan)
		return reducercontract.Result{
			IntentID:        intent.IntentID,
			Domain:          intent.Domain,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "aws cloud runtime drift skipped: input unchanged",
		}, nil
	}

	inputVersion := ""
	if hasFresh {
		inputVersion = freshSnapshot.Fingerprint
	}
	bypassCache := !readinessSignal.gateDisabled && readinessSignal.pending
	rows, err := h.loadDriftEvidenceShared(ctx, intent, inputVersion, bypassCache, plan)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load aws cloud runtime drift evidence: %w", err)
	}

	// A delta plan narrows the loaded rows to the diff before
	// classification and bounds the retire set to the diff's keys, so
	// untouched ARNs are neither reclassified nor retired.
	evaluatedARNs := evaluatedAWSCloudRuntimeDriftARNs(rows)
	if plan != nil && plan.Mode == AWSDriftIncrementalModeDelta {
		rows = FilterAddressedRowsToDiff(rows, plan.Diff)
		evaluatedARNs = plan.Diff.ChangedKeys()
	}

	pack := rules.MultiCloudRuntimeDriftRulePack()
	evaluation, totalEvaluated, ltSummary, err := evaluateAWSCloudRuntimeDriftRulePack(pack, rows, intent.ScopeID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("evaluate aws cloud runtime drift rule pack: %w", err)
	}

	admitted := admittedAWSCloudRuntimeDriftCandidates(evaluation)
	ambiguousAbstained := countAmbiguousAWSCloudRuntimeDriftCandidates(evaluation)
	if ambiguousAbstained > 0 && h.Logger != nil {
		h.Logger.LogAttrs(ctx, slog.LevelWarn, "aws cloud runtime drift candidates abstained as ambiguous",
			log.Domain(string(intent.Domain)),
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.String("drift.pack", rules.AWSCloudRuntimeDriftPackName),
			slog.Int("ambiguous_abstained", ambiguousAbstained),
		)
	}
	summary := summarizeAWSCloudRuntimeDriftCandidates(admitted)
	if plan != nil && plan.Mode == AWSDriftIncrementalModeFull && plan.Reason == AWSDriftIncrementalReasonAuditDue {
		h.recordAuditCorrections(ctx, intent, rows, admitted, plan.Diff)
	}
	h.recordIncrementalClassified(ctx, plan, len(evaluatedARNs))

	decision, err := h.applyStatePendingWaitPostLoad(ctx, readinessSignal, admitted, intent, evidenceAsOf)
	if err != nil {
		return reducercontract.Result{}, err
	}
	// Log the deferral only for a recorded wait: a ReadWait failure carries a
	// zero decision, a clear failure means the condition resolved, and a
	// settle-record failure decided abandoned — none of them deferred.
	if decision.Defer {
		h.invalidateDriftEvidenceCache(intent, inputVersion)
		h.logStatePendingDefer(ctx, intent, admitted, decision.Elapsed)
		return reducercontract.Result{}, newAWSCloudRuntimeDriftStatePendingError(intent.ScopeID, intent.GenerationID)
	}

	writeResult, err := h.Writer.WriteAWSCloudRuntimeDriftFindings(ctx, AWSCloudRuntimeDriftWrite{
		IntentID:      intent.IntentID,
		ScopeID:       intent.ScopeID,
		GenerationID:  intent.GenerationID,
		SourceSystem:  intent.SourceSystem,
		Cause:         intent.Cause,
		Candidates:    admitted,
		Summary:       summary,
		EvidenceAsOf:  evidenceAsOf,
		FencingToken:  fencingToken,
		EvaluatedARNs: evaluatedARNs,
	})
	if err != nil {
		h.invalidateDriftEvidenceCache(intent, inputVersion)
		if isAWSCloudRuntimeDriftWriteSuperseded(err) {
			h.logWriteSuperseded(ctx, intent)
		}
		return reducercontract.Result{}, fmt.Errorf("write aws cloud runtime drift findings: %w", err)
	}

	cloudruntime.RecordEvaluation(ctx, h.Instruments, evaluation)
	fullRun := plan == nil || plan.Mode == AWSDriftIncrementalModeFull
	if err := h.recordReopenSnapshot(ctx, intent, freshSnapshot, hasFresh, fullRun); err != nil {
		return reducercontract.Result{}, err
	}
	h.logAdmittedBatch(ctx, intent, totalEvaluated, admitted, summary, writeResult.CanonicalWrites, factwrite.Now(h.Now).Sub(evidenceAsOf))
	h.logLaunchTemplateAMIRegressionEvaluation(ctx, intent, ltSummary)

	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   intent.Domain,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: awsCloudRuntimeDriftSummary(
			totalEvaluated,
			summary,
			writeResult.CanonicalWrites,
		),
		CanonicalWrites: writeResult.CanonicalWrites,
	}, nil
}

// recordReopenSnapshot stores the ARN snapshot of a run that is about to
// succeed, fenced on its exact claim (#10878). It runs after the durable
// write, so a crash before it leaves the previous row, which no longer
// matches and re-opens the item. An unclaimed run, or a run without a
// recorder, records nothing: without a claim there is nothing to fence the
// write on — the next maintenance pass re-opens the item. preloaded is the
// fresh snapshot the run's plan was built from: reusing it records exactly
// the input the plan diffed instead of reloading the same generation and
// risking a mid-run input move. Without one the snapshot loads here, which
// needs the snapshot loader. fullRun marks a complete re-derivation, which
// advances the row's audit clock; a delta preserves it (#11018 P1).
func (h AWSCloudRuntimeDriftHandler) recordReopenSnapshot(
	ctx context.Context,
	intent reducercontract.Intent,
	preloaded reducercontract.AWSDriftReopenSnapshot,
	hasPreloaded bool,
	fullRun bool,
) error {
	if h.ReopenFingerprintRecorder == nil || intent.ClaimedAt == nil {
		return nil
	}
	snapshot := preloaded
	if !hasPreloaded {
		if h.SnapshotLoader == nil {
			return nil
		}
		var err error
		snapshot, err = h.SnapshotLoader.LoadAWSDriftARNSnapshot(ctx, intent.ScopeID, intent.GenerationID)
		if err != nil {
			return fmt.Errorf("load aws drift arn snapshot: %w", err)
		}
	}
	if err := h.ReopenFingerprintRecorder.RecordAWSDriftReopenFingerprint(
		ctx, intent.IntentID, intent.ClaimedAt.UTC(), snapshot, fullRun,
	); err != nil {
		return fmt.Errorf("record aws drift reopen fingerprint: %w", err)
	}
	return nil
}

func countAmbiguousAWSCloudRuntimeDriftCandidates(evaluation engine.Evaluation) int {
	n := 0
	for _, result := range evaluation.Results {
		if result.Candidate.State == model.CandidateStateAmbiguous {
			n++
		}
	}
	return n
}

func admittedAWSCloudRuntimeDriftCandidates(evaluation engine.Evaluation) []model.Candidate {
	out := make([]model.Candidate, 0, len(evaluation.Results))
	for _, result := range evaluation.Results {
		if result.Candidate.State == model.CandidateStateAdmitted {
			out = append(out, result.Candidate)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CorrelationKey != out[j].CorrelationKey {
			return out[i].CorrelationKey < out[j].CorrelationKey
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func awsCloudRuntimeDriftSummary(
	evaluated int,
	summary cloudruntime.Summary,
	canonicalWrites int,
) string {
	return fmt.Sprintf(
		"aws cloud runtime drift evaluated=%d orphaned=%d unmanaged=%d ambiguous=%d unknown=%d "+
			"image_version_drift=%d value_comparison_inconclusive=%d launch_template_ami_regression=%d canonical_writes=%d",
		evaluated,
		summary.OrphanedResources,
		summary.UnmanagedResources,
		summary.AmbiguousResources,
		summary.UnknownResources,
		summary.ImageVersionDriftResources,
		summary.ValueComparisonInconclusiveResources,
		summary.LaunchTemplateAMIRegressionResources,
		canonicalWrites,
	)
}

func summarizeAWSCloudRuntimeDriftCandidates(candidates []model.Candidate) cloudruntime.Summary {
	var summary cloudruntime.Summary
	for _, candidate := range candidates {
		switch cloudruntime.FindingKind(awsCloudRuntimeFindingKind(candidate)) {
		case cloudruntime.FindingKindOrphanedCloudResource:
			summary.OrphanedResources++
		case cloudruntime.FindingKindUnmanagedCloudResource:
			summary.UnmanagedResources++
		case cloudruntime.FindingKindAmbiguousCloudResource:
			summary.AmbiguousResources++
		case cloudruntime.FindingKindUnknownCloudResource:
			summary.UnknownResources++
		case cloudruntime.FindingKindImageVersionDrift:
			summary.ImageVersionDriftResources++
		case cloudruntime.FindingKindValueComparisonInconclusive:
			summary.ValueComparisonInconclusiveResources++
		case cloudruntime.FindingKind(cloudruntime.FindingKindLaunchTemplateAMIRegression):
			summary.LaunchTemplateAMIRegressionResources++
		}
	}
	return summary
}

// logAdmittedBatch writes one DEBUG line per admitted finding and a single
// INFO batch summary. The per-finding line used to be INFO, and at production
// volume it rotated the engine startup evidence out of the retained container
// log within minutes (#7989). Admitted-finding volume stays visible without
// log lines through eshu_dp_correlation_rule_matches_total and the
// orphan/unmanaged counters RecordEvaluation already emits.
func (h AWSCloudRuntimeDriftHandler) logAdmittedBatch(
	ctx context.Context,
	intent reducercontract.Intent,
	evaluated int,
	candidates []model.Candidate,
	summary cloudruntime.Summary,
	canonicalWrites int,
	duration time.Duration,
) {
	if h.Logger == nil {
		return
	}
	for _, candidate := range candidates {
		attrs := []slog.Attr{
			log.Domain(string(intent.Domain)),
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.String("drift.pack", rules.AWSCloudRuntimeDriftPackName),
			slog.String("drift.kind", awsCloudRuntimeFindingKind(candidate)),
		}
		attrs = append(attrs, telemetry.SafeResourceLogAttrs(candidate.CorrelationKey)...)
		h.Logger.LogAttrs(ctx, slog.LevelDebug, "aws cloud runtime drift finding admitted", attrs...)
	}
	h.Logger.LogAttrs(ctx, slog.LevelInfo, "aws cloud runtime drift batch admitted",
		log.Domain(string(intent.Domain)),
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("drift.pack", rules.AWSCloudRuntimeDriftPackName),
		slog.Int("evaluated", evaluated),
		slog.Int("admitted", len(candidates)),
		slog.Int("canonical_writes", canonicalWrites),
		slog.Duration("duration", duration),
		slog.Int("orphaned", summary.OrphanedResources),
		slog.Int("unmanaged", summary.UnmanagedResources),
		slog.Int("ambiguous", summary.AmbiguousResources),
		slog.Int("unknown", summary.UnknownResources),
		slog.Int("image_version_drift", summary.ImageVersionDriftResources),
		slog.Int("value_comparison_inconclusive", summary.ValueComparisonInconclusiveResources),
		slog.Int("launch_template_ami_regression", summary.LaunchTemplateAMIRegressionResources),
	)
}

func awsCloudRuntimeFindingKind(candidate model.Candidate) string {
	for _, atom := range candidate.Evidence {
		if atom.EvidenceType == cloudruntime.EvidenceTypeFindingKind {
			return strings.TrimSpace(atom.Value)
		}
	}
	return ""
}
