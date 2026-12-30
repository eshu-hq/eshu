// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployable

import (
	"context"
	"fmt"
	"log/slog"

	contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Closed outcome values for the DeployableUnitEdgeVerify counter, the span
// attribute, and the WARN verdict.
const (
	edgeVerifyPresent       = "present"
	edgeVerifyMissingTarget = "missing_target"
	edgeVerifyMissingEdge   = "missing_edge"
	edgeVerifyProbeError    = "probe_error"
)

// deployableUnitEdgeProbeCypher reads one CORRELATES_DEPLOYABLE_UNIT edge.
// It is a single pattern: one MATCH, both endpoints anchored on the unique
// Repository.id, and the relationship property in WHERE rather than inline.
// The multi-clause shape of the pre-write target probe is deliberately not
// reused (#8315).
const deployableUnitEdgeProbeCypher = "MATCH (:Repository {id: $source_repo_id})-[rel:CORRELATES_DEPLOYABLE_UNIT]->(:Repository {id: $target_repo_id})\n" +
	"WHERE rel.evidence_source = $evidence_source\nRETURN 1 LIMIT 1"

// repositoryPresenceProbeCypher reads one Repository node by its unique id.
const repositoryPresenceProbeCypher = "MATCH (:Repository {id: $repo_id})\nRETURN 1 LIMIT 1"

// BuildEdgeProbe builds the single-pattern CORRELATES_DEPLOYABLE_UNIT probe statement.
func BuildEdgeProbe(sourceRepoID, targetRepoID, evidenceSource string) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalProbe,
		Cypher:    deployableUnitEdgeProbeCypher,
		Parameters: map[string]any{
			"source_repo_id":  sourceRepoID,
			"target_repo_id":  targetRepoID,
			"evidence_source": evidenceSource,
		},
	}
}

// BuildRepositoryPresenceProbe reads one Repository node by its unique id.
func BuildRepositoryPresenceProbe(repoID string) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalProbe,
		Cypher:     repositoryPresenceProbeCypher,
		Parameters: map[string]any{"repo_id": repoID},
	}
}

// deployableUnitEdgeUnverifiedError fails a deployable_unit_correlation run
// whose edge write reported success while the edge is absent and both
// endpoint Repository nodes exist. That is not a timing state, so the class
// counts toward the retry budget and a repeat dead-letters loudly.
type deployableUnitEdgeUnverifiedError struct {
	sourceRepoID   string
	targetRepoID   string
	sampleIntentID string
}

func (e *deployableUnitEdgeUnverifiedError) Error() string {
	return fmt.Sprintf(
		"CORRELATES_DEPLOYABLE_UNIT edge %q -> %q is absent after a successful write although both Repository nodes exist (sample intent %q)",
		e.sourceRepoID, e.targetRepoID, e.sampleIntentID,
	)
}

// Retryable keeps the run queued; the counting class bounds the retries.
func (e *deployableUnitEdgeUnverifiedError) Retryable() bool { return true }

// FailureClass tags the error with the counting
// contractfailure.DeployableUnitEdgeWriteUnverifiedFailureClass.
func (e *deployableUnitEdgeUnverifiedError) FailureClass() string {
	return contractfailure.DeployableUnitEdgeWriteUnverifiedFailureClass
}

// RowEndpoints returns the endpoint repository ids of a deployable-unit row
// and whether the write path can route it. It is the one routability rule
// shared by the upsert row map and the #8283 post-write verification, so
// verification probes exactly the rows the write sent.
func RowEndpoints(payload map[string]any) (repoID, deploymentRepoID string, routable bool) {
	repoID = sourcecypher.PayloadString(payload, "repo_id")
	deploymentRepoID = sourcecypher.PayloadString(payload, "deployment_repo_id")
	if repoID == "" || deploymentRepoID == "" ||
		sourcecypher.PayloadString(payload, "deployable_unit_key") == "" ||
		sourcecypher.PayloadString(payload, "correlation_key") == "" {
		return "", "", false
	}
	return repoID, deploymentRepoID, true
}

// MissingTargetError reports an absent Repository endpoint found while
// verifying a CORRELATES_DEPLOYABLE_UNIT write.
type MissingTargetError struct {
	Domain         string
	BatchRows      int
	SampleRepoID   string
	SampleIntentID string
}

// Error formats the missing-target verification failure.
func (e *MissingTargetError) Error() string {
	return fmt.Sprintf(
		"%s batch of %d row(s) has no graph target (sample repo %q intent %q)",
		e.Domain, e.BatchRows, e.SampleRepoID, e.SampleIntentID,
	)
}

// ProbeError reports a backend failure while probing a
// CORRELATES_DEPLOYABLE_UNIT write.
type ProbeError struct {
	Domain         string
	BatchRows      int
	SampleIntentID string
	Err            error
}

// Error formats the probe verification failure.
func (e *ProbeError) Error() string {
	return fmt.Sprintf(
		"%s batch of %d row(s) target probe failed (sample intent %q): %v",
		e.Domain, e.BatchRows, e.SampleIntentID, e.Err,
	)
}

// Unwrap returns the underlying probe error.
func (e *ProbeError) Unwrap() error { return e.Err }

// VerifyConfig supplies the executor, telemetry, and logger for VerifyEdges.
type VerifyConfig struct {
	Executor    sourcecypher.Executor
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// VerifyEdges proves every routable admitted CORRELATES_DEPLOYABLE_UNIT row is
// present in the graph after WriteEdges returned (#8283, verified success).
func VerifyEdges(
	ctx context.Context,
	cfg VerifyConfig,
	rows []sharedintent.Row,
	evidenceSource string,
) error {
	prober, ok := cfg.Executor.(sourcecypher.ProbeExecutor)
	if !ok {
		return contractfailure.ErrDeployableUnitEdgeVerificationUnavailable
	}
	seen := make(map[[2]string]struct{}, len(rows))
	present := 0
	for _, row := range rows {
		source, target, routable := RowEndpoints(row.Payload)
		if !routable {
			continue
		}
		pair := [2]string{source, target}
		if _, dup := seen[pair]; dup {
			continue
		}
		seen[pair] = struct{}{}
		outcome, absentRepoID, err := probeDeployableUnitEdge(ctx, prober, pair, evidenceSource)
		recordEdgeVerify(ctx, cfg.Instruments, outcome)
		if outcome == edgeVerifyPresent {
			present++
			continue
		}
		finishEdgeVerify(ctx, outcome, present, len(seen))
		warnEdgeVerify(cfg.Logger, outcome, pair, row.IntentID, evidenceSource, present, err)
		switch outcome {
		case edgeVerifyMissingTarget:
			return &MissingTargetError{
				Domain:         reducercontract.DomainDeployableUnitEdges,
				BatchRows:      len(rows),
				SampleRepoID:   absentRepoID,
				SampleIntentID: row.IntentID,
			}
		case edgeVerifyMissingEdge:
			return &deployableUnitEdgeUnverifiedError{
				sourceRepoID:   pair[0],
				targetRepoID:   pair[1],
				sampleIntentID: row.IntentID,
			}
		default:
			return &ProbeError{
				Domain:         reducercontract.DomainDeployableUnitEdges,
				BatchRows:      len(rows),
				SampleIntentID: row.IntentID,
				Err:            err,
			}
		}
	}
	finishEdgeVerify(ctx, edgeVerifyPresent, present, len(seen))
	return nil
}

// probeDeployableUnitEdge returns the verdict for one edge and, for
// missing_target, the id of the absent endpoint.
func probeDeployableUnitEdge(
	ctx context.Context,
	prober sourcecypher.ProbeExecutor,
	pair [2]string,
	evidenceSource string,
) (outcome string, absentRepoID string, err error) {
	found, err := prober.ExecuteProbe(ctx, BuildEdgeProbe(pair[0], pair[1], evidenceSource))
	if err != nil {
		return edgeVerifyProbeError, "", err
	}
	if found {
		return edgeVerifyPresent, "", nil
	}
	for _, repoID := range pair {
		exists, err := prober.ExecuteProbe(ctx, BuildRepositoryPresenceProbe(repoID))
		if err != nil {
			return edgeVerifyProbeError, "", err
		}
		if !exists {
			return edgeVerifyMissingTarget, repoID, nil
		}
	}
	return edgeVerifyMissingEdge, "", nil
}

func recordEdgeVerify(ctx context.Context, instruments *telemetry.Instruments, outcome string) {
	if instruments == nil || instruments.DeployableUnitEdgeVerify == nil {
		return
	}
	instruments.DeployableUnitEdgeVerify.Add(ctx, 1, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}

// finishEdgeVerify stamps the verification verdict on the caller's span (the
// reducer's handler span), so a trace shows why a run recorded or skipped its
// reopen fingerprint.
func finishEdgeVerify(ctx context.Context, outcome string, present, probed int) {
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.String("deployable_unit_edge_verify_outcome", outcome),
		attribute.Int("deployable_unit_edges_verified", present),
		attribute.Int("deployable_unit_edges_probed", probed),
	)
}

func warnEdgeVerify(
	logger *slog.Logger,
	outcome string,
	pair [2]string,
	intentID string,
	evidenceSource string,
	present int,
	err error,
) {
	if logger == nil {
		return
	}
	attrs := []any{
		"domain", reducercontract.DomainDeployableUnitEdges,
		"verdict", outcome,
		"source_repo_id", pair[0],
		"target_repo_id", pair[1],
		"sample_intent_id", intentID,
		"evidence_source", evidenceSource,
		"edges_verified_before_miss", present,
	}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	logger.Warn("deployable unit edge not verified after write, the run records no reopen fingerprint", attrs...)
}
