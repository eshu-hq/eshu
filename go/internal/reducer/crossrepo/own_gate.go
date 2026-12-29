// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"fmt"
	"time"

	crossrepocontract "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

const (
	// DeployableUnitCorrelationProducerDeadLetteredFailureClass aliases Layer 0.
	DeployableUnitCorrelationProducerDeadLetteredFailureClass = crossrepocontract.DeployableUnitCorrelationProducerDeadLetteredFailureClass
	// WorkloadMaterializationProducerDeadLetteredFailureClass aliases Layer 0.
	WorkloadMaterializationProducerDeadLetteredFailureClass = crossrepocontract.WorkloadMaterializationProducerDeadLetteredFailureClass
	// DeployableUnitCorrelationProducerMissingFailureClass aliases Layer 0.
	DeployableUnitCorrelationProducerMissingFailureClass = crossrepocontract.DeployableUnitCorrelationProducerMissingFailureClass
	// WorkloadMaterializationProducerMissingFailureClass aliases Layer 0.
	WorkloadMaterializationProducerMissingFailureClass = crossrepocontract.WorkloadMaterializationProducerMissingFailureClass
)

// ownGateClasses names the two counting classes of one own-gate consumer.
type ownGateClasses struct {
	deadLettered string
	missing      string
}

// ownGateClassesByDomain is the single source of the own-gate consumers and
// their counting classes. A domain outside this map never counts.
var ownGateClassesByDomain = map[reducercontract.Domain]ownGateClasses{
	reducercontract.DomainDeployableUnitCorrelation: {
		deadLettered: DeployableUnitCorrelationProducerDeadLetteredFailureClass,
		missing:      DeployableUnitCorrelationProducerMissingFailureClass,
	},
	reducercontract.DomainWorkloadMaterialization: {
		deadLettered: WorkloadMaterializationProducerDeadLetteredFailureClass,
		missing:      WorkloadMaterializationProducerMissingFailureClass,
	},
}

// ProducerDeadLetteredFailureClasses aliases the Layer 0 class list.
var ProducerDeadLetteredFailureClasses = crossrepocontract.ProducerDeadLetteredFailureClasses

// ProducerMissingFailureClasses aliases the Layer 0 class list.
var ProducerMissingFailureClasses = crossrepocontract.ProducerMissingFailureClasses

// OwnGateConsumerDomains returns the own-gate consumer domains, sorted.
func OwnGateConsumerDomains() []reducercontract.Domain {
	return crossrepocontract.OwnGateConsumerDomains[reducercontract.Domain]()
}

// ProducerState aliases the Layer 0 producer state DTO.
type ProducerState = crossrepocontract.ProducerState

// ProducerLookup aliases the Layer 0 producer lookup callback.
type ProducerLookup = crossrepocontract.ProducerLookup

// OwnGateVerdict is the answer of EvaluateOwnGate. Ready means the pass may
// read resolved relationships. Otherwise a non-nil Err must be returned as is
// (a counting failure or a classified lookup failure), and a nil Err means the
// caller returns its unchanged non-counting deferral with ProducerDetail
// appended to the message.
type OwnGateVerdict struct {
	Ready          bool
	ProducerDetail string
	Err            error
}

// EvaluateOwnGate is the own-generation readiness gate of
// deployable_unit_correlation and workload_materialization (#6184), plus the
// #7597 producer check that bounds it.
//
// The gate is vacuous without candidates and open when activeLookup is nil.
// An activeLookup error keeps today's plain deferral and does not read the
// producer. Only when the own generation reads inactive does it read the
// newest deployment_mapping row of the same scope generation, so the extra
// read runs only in the branch that already defers:
//
//   - scope moved to another generation, or producer pending, claimed,
//     running, retrying, superseded, succeeded: plain deferral, no time bound
//     (a live producer's own retry budget already bounds it);
//   - producer dead_letter (or legacy failed): ProducerDeadLetteredError,
//     which counts toward the retry budget;
//   - no producer row but a relationship_generations row that is not active
//     (re-resolution in progress, e.g. after a refinalize): plain deferral,
//     no time bound;
//   - neither a producer row nor a relationship generation row: deferral
//     bounded by crossscope.ProducerReadinessMaxWait from
//     crossscope.ReadinessCycleAnchor, then ProducerMissingError;
//   - lookup error: factload.ClassifyFactLoadError, never a deferral.
//
// now must be the caller's clock reading for this pass.
func EvaluateOwnGate(
	ctx context.Context,
	activeLookup func(generationID string) (bool, error),
	producerLookup ProducerLookup,
	intent reducercontract.Intent,
	hasCandidates bool,
	now time.Time,
) OwnGateVerdict {
	if !hasCandidates || activeLookup == nil {
		return OwnGateVerdict{Ready: true}
	}
	active, err := activeLookup(intent.GenerationID)
	if err == nil && active {
		return OwnGateVerdict{Ready: true}
	}
	if err != nil || producerLookup == nil {
		return OwnGateVerdict{}
	}
	state, err := producerLookup(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return OwnGateVerdict{Err: factload.ClassifyFactLoadError(fmt.Errorf(
			"look up deployment_mapping producer for scope %s generation %s: %w",
			intent.ScopeID, intent.GenerationID, err,
		))}
	}
	return producerVerdict(intent, state, now)
}

// producerVerdict maps a read producer state to the gate's answer.
func producerVerdict(intent reducercontract.Intent, state ProducerState, now time.Time) OwnGateVerdict {
	if state.ScopeActiveGenerationID != intent.GenerationID {
		return OwnGateVerdict{ProducerDetail: fmt.Sprintf(
			"scope active generation is %q, not this generation; if this generation is older, the claim path retires it",
			state.ScopeActiveGenerationID,
		)}
	}
	classes, counted := ownGateClassesByDomain[intent.Domain]
	switch {
	case state.Status == "dead_letter" || state.Status == "failed":
		if !counted {
			return OwnGateVerdict{ProducerDetail: producerStateDetail(state)}
		}
		return OwnGateVerdict{Err: ProducerDeadLetteredError{
			failureClass: classes.deadLettered, consumer: intent, producer: state,
		}}
	case state.Status != "":
		return OwnGateVerdict{ProducerDetail: producerStateDetail(state)}
	case state.RelationshipGenerationStatus != "":
		return OwnGateVerdict{ProducerDetail: fmt.Sprintf(
			"no deployment_mapping work item yet and relationship generation status=%s; re-resolution in progress",
			state.RelationshipGenerationStatus,
		)}
	case !counted:
		return OwnGateVerdict{ProducerDetail: "no deployment_mapping work item exists for this generation yet"}
	default:
		return missingProducerVerdict(intent, classes.missing, now)
	}
}

// missingProducerVerdict defers while the repair cycle is younger than the
// bound and counts once it is not. A zero anchor means elapsed time is
// unknown, not infinite, so it keeps deferring (see
// crossscope.ReadinessCycleAnchor).
func missingProducerVerdict(intent reducercontract.Intent, class string, now time.Time) OwnGateVerdict {
	anchor := crossscope.ReadinessCycleAnchor(intent)
	if anchor.IsZero() || now.Sub(anchor) < crossscope.ProducerReadinessMaxWait {
		return OwnGateVerdict{ProducerDetail: "no deployment_mapping work item or relationship generation exists for this generation yet"}
	}
	return OwnGateVerdict{Err: ProducerMissingError{failureClass: class, consumer: intent, elapsed: now.Sub(anchor)}}
}

// detail renders the producer evidence appended to a deferral message.
func producerStateDetail(s ProducerState) string {
	return fmt.Sprintf("deployment_mapping producer %s status=%s failure_class=%s",
		s.WorkItemID, s.Status, s.FailureClass)
}

// ProducerDeadLetteredError fails an own-gate pass whose deployment_mapping
// producer is dead-lettered (or legacy failed). Retryable() keeps it on the ordinary counted
// retry path and FailureClass() returns an unenrolled class, so attempt_count
// advances and MaxAttempts dead-letters the consumer.
//
// It must not wrap or unwrap to the own-gate deferral: errors.As would find
// that error's non-counting class and the failure would silently never count
// (the #6759 rule, see deploymentSourceTargetWaitExceededError in the reducer
// root).
type ProducerDeadLetteredError struct {
	failureClass string
	consumer     reducercontract.Intent
	producer     ProducerState
}

// Error names the producer work item and its failure class.
func (e ProducerDeadLetteredError) Error() string {
	return fmt.Sprintf(
		"own relationship generation for scope %s generation %s cannot activate while deployment_mapping producer %s is %s (failure_class=%s); counting this %s failure toward the retry budget; replay the producer, and its activation reopens this item",
		e.consumer.ScopeID, e.consumer.GenerationID, e.producer.WorkItemID, e.producer.Status,
		e.producer.FailureClass, e.consumer.Domain,
	)
}

// Retryable opts the failure into the normal counted queue retries.
func (ProducerDeadLetteredError) Retryable() bool { return true }

// FailureClass returns the consumer domain's producer-terminal class.
func (e ProducerDeadLetteredError) FailureClass() string { return e.failureClass }

// ProducerMissingError fails an own-gate pass whose scope generation has had
// neither a deployment_mapping row nor a relationship_generations row for
// longer than crossscope.ProducerReadinessMaxWait. Retryable with an
// unenrolled *_producer_missing class, so it counts toward MaxAttempts and its
// dead letter is distinguishable from retry_exhausted.
type ProducerMissingError struct {
	failureClass string
	consumer     reducercontract.Intent
	elapsed      time.Duration
}

// Error reports the elapsed wait against the bound.
func (e ProducerMissingError) Error() string {
	return fmt.Sprintf(
		"own relationship generation for scope %s generation %s still inactive and neither a deployment_mapping work item nor a relationship generation exists after %s (bound %s); counting this %s failure toward the retry budget",
		e.consumer.ScopeID, e.consumer.GenerationID, e.elapsed.Round(time.Second),
		crossscope.ProducerReadinessMaxWait, e.consumer.Domain,
	)
}

// Retryable opts the bounded failure into the normal counted queue retries.
func (ProducerMissingError) Retryable() bool { return true }

// FailureClass returns the consumer domain's producer-missing class.
func (e ProducerMissingError) FailureClass() string { return e.failureClass }
