// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// SecretsIAMTrustChainState names the reducer read-model truth state for one
// secrets/IAM path, posture observation, or gap.
type SecretsIAMTrustChainState string

const (
	// SecretsIAMTrustChainStateExact means every required source hop resolved
	// through explicit redaction-safe evidence.
	SecretsIAMTrustChainStateExact SecretsIAMTrustChainState = "exact"
	// SecretsIAMTrustChainStatePartial means some source evidence exists but at
	// least one required hop is missing or broad.
	SecretsIAMTrustChainStatePartial SecretsIAMTrustChainState = "partial"
	// SecretsIAMTrustChainStateUnresolved means a required hop did not resolve.
	SecretsIAMTrustChainStateUnresolved SecretsIAMTrustChainState = "unresolved"
	// SecretsIAMTrustChainStateStale means same-source generations disagree for
	// evidence that must be current together.
	SecretsIAMTrustChainStateStale SecretsIAMTrustChainState = "stale"
	// SecretsIAMTrustChainStatePermissionHidden means a source reported hidden
	// evidence rather than a complete empty result.
	SecretsIAMTrustChainStatePermissionHidden SecretsIAMTrustChainState = "permission_hidden"
	// SecretsIAMTrustChainStateUnsupported means an uncollected policy layer is
	// required for exact truth.
	SecretsIAMTrustChainStateUnsupported SecretsIAMTrustChainState = "unsupported"
)

// SecretsIAMTrustChainReadModels groups all reducer-owned read-model outputs
// for one secrets/IAM evidence packet.
type SecretsIAMTrustChainReadModels struct {
	IdentityTrustChains          []SecretsIAMIdentityTrustChain
	PrivilegePostureObservations []SecretsIAMPrivilegePostureObservation
	SecretAccessPaths            []SecretsIAMSecretAccessPath
	PostureGaps                  []SecretsIAMPostureGap
	VaultCloudBridges            []SecretsIAMVaultCloudBridge
}

// SecretsIAMIdentityTrustChain is an explainable workload-to-identity chain.
// Identifiers are stable fingerprints or source-safe object IDs; raw IAM role
// ARNs, ServiceAccount names, namespaces, Vault role names, and paths are not
// stored.
type SecretsIAMIdentityTrustChain struct {
	ChainID               string
	State                 SecretsIAMTrustChainState
	Confidence            string
	ServiceAccountJoinKey string
	WorkloadObjectID      string
	WorkloadKind          string
	IAMRoleFingerprint    string
	// IAMRoleCloudResourceUID is the redaction-safe CloudResource node uid for the
	// assumed IAM role, when it is resolvable at trust-chain build time. It lets
	// the graph projection promote SECRETS_IAM_ASSUMES_IAM_ROLE to the existing
	// IAM-role CloudResource node. It is empty when the build site cannot resolve a
	// joinable identity, in which case the edge stays skipped+counted (ADR #1314
	// §5.1). The raw role ARN is never stored; this is the same one-way uid the AWS
	// resource projection computes.
	IAMRoleCloudResourceUID string
	// IAMRoleAssumeMode is the bounded assume-mode classification
	// (web_identity / pod_identity) for the IAM-role edge, or empty when
	// unclassified. It never encodes a role name, ARN, or account value.
	IAMRoleAssumeMode                 string
	GCPServiceAccountFingerprint      string
	GCPServiceAccountCloudResourceUID string
	GCPServiceAccountAssumeMode       string
	VaultRoleJoinKey                  string
	VaultMountJoinKey                 string
	VaultPolicyJoinKeys               []string
	EvidenceFactIDs                   []string
	MissingEvidence                   []string
	SourceScopes                      []string
	SourceGenerations                 []string
}

// SecretsIAMPrivilegePostureObservation records risky broad or partial posture
// evidence that must not become an exact path.
type SecretsIAMPrivilegePostureObservation struct {
	ObservationID      string
	RiskType           string
	Severity           string
	State              SecretsIAMTrustChainState
	Confidence         string
	SubjectFingerprint string
	Reason             string
	EvidenceFactIDs    []string
}

// SecretsIAMSecretAccessPath is a Vault policy-to-KV metadata path reachable
// from an exact identity chain.
type SecretsIAMSecretAccessPath struct {
	PathID                         string
	ChainID                        string
	State                          SecretsIAMTrustChainState
	Confidence                     string
	KVPathFingerprint              string
	VaultMountJoinKey              string
	VaultPolicyJoinKey             string
	CloudProvider                  string
	CloudSecretResourceFingerprint string
	Capabilities                   []string
	// MatchBasis is plaintext_glob when the ACL rule's plaintext path matched
	// the KV mount and secret path, or fingerprint_exact for the legacy
	// fingerprint join used when either side lacks plaintext. Empty on cloud
	// secret paths.
	MatchBasis string
	// AccessSegment is the KV v2 endpoint the winning rule governs: data or
	// metadata. Metadata access never projects GRANTS_SECRET_READ. Empty for a
	// legacy fingerprint match or a cloud secret path.
	AccessSegment   string
	EvidenceFactIDs []string
}

// SecretsIAMPostureGap records missing, stale, hidden, or unsupported evidence
// that prevents exact trust-chain truth.
type SecretsIAMPostureGap struct {
	GapID                 string
	GapType               string
	State                 SecretsIAMTrustChainState
	Reason                string
	ServiceAccountJoinKey string
	EvidenceFactIDs       []string
	MissingEvidence       []string
	UnsupportedLayers     []string
}

// SecretsIAMTrustChainLoadStats summarizes the bounded evidence load.
type SecretsIAMTrustChainLoadStats struct {
	SeedFactCount   int
	LoadedFactCount int
	// ExpansionPasses counts the cross-scope frontier passes the loader ran
	// after the seed load (0 when the seed carried no join anchors).
	ExpansionPasses int
	Truncated       bool
}

// SecretsIAMTrustChainEvidenceLoader loads the source-fact packet used by the
// secrets/IAM trust-chain reducer. Implementations should bound reads by the
// trigger fact's explicit join anchors and return unsupported/partial evidence
// instead of broad active-table scans.
type SecretsIAMTrustChainEvidenceLoader interface {
	LoadSecretsIAMTrustChainEvidence(
		context.Context,
		reducercontract.Intent,
	) ([]facts.Envelope, SecretsIAMTrustChainLoadStats, error)
}

// SecretsIAMTrustChainWrite carries one reducer publication request.
type SecretsIAMTrustChainWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Models       SecretsIAMTrustChainReadModels
	LoadStats    SecretsIAMTrustChainLoadStats
}

// SecretsIAMTrustChainWriteResult summarizes durable read-model writes.
type SecretsIAMTrustChainWriteResult struct {
	FactsWritten    int
	EvidenceSummary string
}

// SecretsIAMTrustChainWriter persists reducer-owned secrets/IAM read models.
type SecretsIAMTrustChainWriter interface {
	WriteSecretsIAMTrustChainReadModels(
		context.Context,
		SecretsIAMTrustChainWrite,
	) (SecretsIAMTrustChainWriteResult, error)
}

// SecretsIAMTrustChainHandler builds secrets/IAM read-model outputs from
// bounded AWS IAM, Kubernetes, and Vault source facts.
type SecretsIAMTrustChainHandler struct {
	EvidenceLoader SecretsIAMTrustChainEvidenceLoader
	Writer         SecretsIAMTrustChainWriter
	// GraphProjectionFollowUp enqueues the graph-projection follow-up intent
	// once this handler's read-model writes commit. Nil skips the enqueue:
	// without a registered projection domain the row would sit unclaimed.
	GraphProjectionFollowUp GraphProjectionFollowUpWriter
	// VaultInventory, when set, projects the generation's Vault structural
	// facts into vault_inventory_current after the trust-chain write commits
	// and before the graph follow-up (#12262). Nil skips the projection.
	VaultInventory VaultInventoryProjector
	// Clock measures phase durations for structured completion logs. Nil falls
	// back to clock.System() so replay and tests can inject a deterministic clock.
	Clock clock.Clock
	// Tracer, when set, wraps the intent in the
	// telemetry.SpanReducerSecretsIAMTrustChain span with one duration event
	// per phase. Nil skips the span; the structured completion log still
	// carries the phase timings.
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
}

func (h SecretsIAMTrustChainHandler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// Handle executes one secrets/IAM reducer intent.
func (h SecretsIAMTrustChainHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainSecretsIAMTrustChain {
		return reducercontract.Result{}, fmt.Errorf("secrets_iam_trust_chain handler does not accept domain %q", intent.Domain)
	}
	if h.EvidenceLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("secrets/IAM trust-chain evidence loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("secrets/IAM trust-chain writer is required")
	}
	// Per-phase timings (#12614): a generation that burns the whole handler
	// bound must say which phase consumed it. The span events and the
	// completion log split load, build, write, and follow-up instead of
	// leaving one opaque duration on the reducer execution span.
	totalStart := h.now()
	var span trace.Span
	if h.Tracer != nil {
		ctx, span = h.Tracer.Start(
			ctx, telemetry.SpanReducerSecretsIAMTrustChain,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}
	var loadDuration, buildDuration, writeDuration, vaultDuration, followUpDuration time.Duration
	failedPhase := ""
	var failureErr error
	defer func() {
		if failedPhase != "" {
			logTrustChainFailure(ctx, intent, failedPhase, failureErr,
				loadDuration, buildDuration, writeDuration, vaultDuration, followUpDuration, h.now().Sub(totalStart))
		}
	}()
	loadStart := h.now()
	envelopes, stats, err := h.EvidenceLoader.LoadSecretsIAMTrustChainEvidence(ctx, intent)
	loadDuration = h.now().Sub(loadStart)
	recordTrustChainPhase(span, "secrets_iam_trust_chain.load", loadDuration)
	if err != nil {
		err = fmt.Errorf("load secrets/IAM trust-chain evidence: %w", err)
		failedPhase, failureErr = "load", err
		recordTrustChainSpanError(span, err)
		return reducercontract.Result{}, err
	}
	if span != nil {
		span.SetAttributes(
			attribute.Int("secrets_iam_trust_chain.seed_fact_count", stats.SeedFactCount),
			attribute.Int("secrets_iam_trust_chain.loaded_fact_count", stats.LoadedFactCount),
			attribute.Int("secrets_iam_trust_chain.expansion_passes", stats.ExpansionPasses),
			attribute.Bool("secrets_iam_trust_chain.truncated", stats.Truncated),
		)
	}
	// BuildSecretsIAMTrustChainReadModels decodes the aws_iam_principal facts it
	// uses to resolve assumed-role CloudResource uids through the factschema seam.
	// A malformed aws_iam_principal fact (a missing required identity field) is
	// quarantined per-fact — the same isolation contract every migrated reducer
	// kind follows — so it is skipped while every VALID trust chain still projects,
	// including the untouched K8s/GCP/Vault chains that never decode an
	// aws_iam_principal. The malformed principal never resolves an IAM-role uid,
	// so no chain resolves against a zero-value identity. It does NOT abort the
	// whole work item. These facts are emitter-guaranteed to carry account_id and
	// region, so a decode failure signals a genuine collector defect; recording it
	// per-fact keeps that visible (counter + structured log + SubSignal) without
	// stalling the scope's other providers.
	buildStart := h.now()
	models, quarantined, err := BuildSecretsIAMTrustChainReadModels(envelopes)
	buildDuration = h.now().Sub(buildStart)
	recordTrustChainPhase(span, "secrets_iam_trust_chain.build", buildDuration)
	if err != nil {
		failedPhase, failureErr = "build", err
		recordTrustChainSpanError(span, err)
		return reducercontract.Result{}, err
	}
	directCounts := countSecretsIAMDirectAWS(models)
	if span != nil {
		span.SetAttributes(
			attribute.Int("secrets_iam_trust_chain.direct_aws_chains", directCounts.exact),
			attribute.Int("secrets_iam_trust_chain.missing_iam_principal_gaps", directCounts.missingPrincipal),
		)
	}
	writeStart := h.now()
	writeResult, err := h.Writer.WriteSecretsIAMTrustChainReadModels(ctx, SecretsIAMTrustChainWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Models:       models,
		LoadStats:    stats,
	})
	writeDuration = h.now().Sub(writeStart)
	recordTrustChainPhase(span, "secrets_iam_trust_chain.write", writeDuration)
	if err != nil {
		err = fmt.Errorf("write secrets/IAM trust-chain read models: %w", err)
		failedPhase, failureErr = "write", err
		recordTrustChainSpanError(span, err)
		return reducercontract.Result{}, err
	}
	vaultStart := h.now()
	vaultQuarantined, err := h.projectVaultInventory(ctx, intent.ScopeID, intent.GenerationID)
	vaultDuration = h.now().Sub(vaultStart)
	recordTrustChainPhase(span, "secrets_iam_trust_chain.vault_inventory", vaultDuration)
	if err != nil {
		failedPhase, failureErr = "vault_inventory", err
		recordTrustChainSpanError(span, err)
		return reducercontract.Result{}, err
	}
	// The Vault inventory projector decodes the same vault_auth_role,
	// vault_acl_policy, and vault_kv_metadata facts as the build above, so a
	// malformed one is quarantined by both; dedupe by fact id and record once.
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainSecretsIAMTrustChain,
		intent.ScopeID, intent.GenerationID, factdecode.DedupeQuarantined(quarantined, vaultQuarantined))
	// The graph-projection intent exists only from here: the projection
	// handler loads the read models this write just committed, and no other
	// producer enqueues it. Enqueueing before the write would let the
	// projection claim an empty generation, succeed vacuously, and never
	// re-run. A failed enqueue fails the intent so the queue retries it;
	// the row's work_item_id is stable per scope generation, so a retry
	// collapses onto the same row instead of duplicating handler work.
	followUpStart := h.now()
	followUpEnqueued := false
	if h.GraphProjectionFollowUp != nil {
		if err := h.GraphProjectionFollowUp.EnqueueGraphProjectionFollowUp(
			ctx, intent.ScopeID, intent.GenerationID, intent.SourceSystem,
		); err != nil {
			followUpDuration = h.now().Sub(followUpStart)
			recordTrustChainPhase(span, "secrets_iam_trust_chain.follow_up", followUpDuration)
			err = fmt.Errorf("enqueue secrets/IAM graph projection follow-up: %w", err)
			failedPhase, failureErr = "follow_up", err
			recordTrustChainSpanError(span, err)
			return reducercontract.Result{}, err
		}
		followUpEnqueued = true
	}
	followUpDuration = h.now().Sub(followUpStart)
	recordTrustChainPhase(span, "secrets_iam_trust_chain.follow_up", followUpDuration)
	h.emitCounters(ctx, models)
	h.emitDirectAWSCounters(ctx, directCounts)
	slog.InfoContext(
		ctx, "secrets/IAM trust-chain completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.Int("seed_fact_count", stats.SeedFactCount),
		slog.Int("loaded_fact_count", stats.LoadedFactCount),
		slog.Int("expansion_passes", stats.ExpansionPasses),
		slog.Bool("truncated", stats.Truncated),
		slog.Bool("graph_projection_followup_enqueued", followUpEnqueued),
		slog.Int("direct_aws_chains", directCounts.exact),
		slog.Int("missing_iam_principal_gaps", directCounts.missingPrincipal),
		slog.Float64("load_seconds", loadDuration.Seconds()),
		slog.Float64("build_seconds", buildDuration.Seconds()),
		slog.Float64("write_seconds", writeDuration.Seconds()),
		slog.Float64("vault_inventory_seconds", vaultDuration.Seconds()),
		slog.Float64("follow_up_seconds", followUpDuration.Seconds()),
		slog.Float64("total_seconds", h.now().Sub(totalStart).Seconds()),
	)
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainSecretsIAMTrustChain,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: secretsIAMTrustChainSummary(models, stats, writeResult.FactsWritten),
		CanonicalWrites: writeResult.FactsWritten,
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// logTrustChainFailure emits the phase durations measured so far on a
// failed intent, with the same keys as the completion log plus
// failed_phase, so an operator without traces sees which phase burned the
// handler bound (#12614). Phases not yet reached report zero; a
// vault_inventory or follow_up failure carries the measured
// vault_inventory_seconds.
func logTrustChainFailure(
	ctx context.Context, intent reducercontract.Intent, phase string, err error,
	load, build, write, vault, followUp, total time.Duration,
) {
	slog.WarnContext(
		ctx, "secrets/IAM trust-chain failed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("failed_phase", phase),
		log.Err(err),
		slog.Float64("load_seconds", load.Seconds()),
		slog.Float64("build_seconds", build.Seconds()),
		slog.Float64("write_seconds", write.Seconds()),
		slog.Float64("vault_inventory_seconds", vault.Seconds()),
		slog.Float64("follow_up_seconds", followUp.Seconds()),
		slog.Float64("total_seconds", total.Seconds()),
	)
}

// recordTrustChainSpanError marks the handler span as failed so a failed
// intent does not look successful in trace search. A nil span is a no-op.
func recordTrustChainSpanError(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

// recordTrustChainPhase adds one duration event for a handler phase. A nil
// span (no tracer wired) is a no-op; the completion log still carries the
// same timings.
func recordTrustChainPhase(span trace.Span, name string, duration time.Duration) {
	if span == nil {
		return
	}
	span.AddEvent(name, trace.WithAttributes(
		attribute.Float64("secrets_iam_trust_chain.duration_seconds", duration.Seconds()),
	))
}

func (h SecretsIAMTrustChainHandler) emitCounters(ctx context.Context, models SecretsIAMTrustChainReadModels) {
	if h.Instruments == nil {
		return
	}
	if h.Instruments.SecretsIAMReducerTrustChains != nil {
		counts := map[SecretsIAMTrustChainState]int{}
		for _, chain := range models.IdentityTrustChains {
			counts[chain.State]++
		}
		for state, count := range counts {
			h.Instruments.SecretsIAMReducerTrustChains.Add(ctx, int64(count), metric.WithAttributes(
				telemetry.AttrResult(string(state)),
				telemetry.AttrConfidence(secretsIAMConfidenceForState(state)),
			))
		}
	}
	if h.Instruments.SecretsIAMPostureObservations != nil {
		for _, observation := range models.PrivilegePostureObservations {
			h.Instruments.SecretsIAMPostureObservations.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrRiskType(observation.RiskType),
				telemetry.AttrSeverity(observation.Severity),
			))
		}
	}
}

func secretsIAMTrustChainSummary(
	models SecretsIAMTrustChainReadModels,
	stats SecretsIAMTrustChainLoadStats,
	factsWritten int,
) string {
	return fmt.Sprintf(
		"secrets/IAM trust-chain seed_facts=%d loaded_facts=%d expansion_passes=%d identity_chains=%d posture_observations=%d secret_access_paths=%d posture_gaps=%d facts_written=%d truncated=%t",
		stats.SeedFactCount,
		stats.LoadedFactCount,
		stats.ExpansionPasses,
		len(models.IdentityTrustChains),
		len(models.PrivilegePostureObservations),
		len(models.SecretAccessPaths),
		len(models.PostureGaps),
		factsWritten,
		stats.Truncated,
	)
}

func secretsIAMConfidenceForState(state SecretsIAMTrustChainState) string {
	if state == SecretsIAMTrustChainStateExact {
		return "exact"
	}
	if state == SecretsIAMTrustChainStateUnsupported || state == SecretsIAMTrustChainStateUnresolved {
		return "unknown"
	}
	return "partial"
}
