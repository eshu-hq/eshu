// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package extensionhost adapts public collector SDK results into the core
// claim-aware collector commit boundary.
package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// NewSource validates component host configuration and builds a claimed source.
// Core-owned fact-kind declarations require live producer grants from
// Config.Grants; without them construction fails exactly as grant-less
// manifest validation rejects them.
func NewSource(config Config) (*Source, error) {
	// The activation gate is the owning decision site for the activation-stage
	// grant signal: report the manifest's core-kind decisions once, whether or
	// not the grant allows, then fail closed on a validation error.
	config.Manifest.ObserveManifestGrants(
		context.Background(), config.GrantObserver, component.GrantStageActivation, config.Grants, time.Now().UTC(),
	)
	if err := config.Manifest.ValidateWithGrants(config.Grants); err != nil {
		return nil, fmt.Errorf("validate component manifest: %w", err)
	}
	if strings.TrimSpace(config.Manifest.Spec.ComponentType) != component.ComponentTypeCollector {
		return nil, fmt.Errorf("extension host admits only componentType %q", component.ComponentTypeCollector)
	}
	instanceID := strings.TrimSpace(config.CollectorInstanceID)
	if instanceID == "" {
		return nil, errors.New("collector instance id is required")
	}
	if strings.TrimSpace(string(config.ScopeKind)) == "" {
		return nil, errors.New("scope kind is required")
	}
	if strings.TrimSpace(config.ConfigHandle) == "" {
		return nil, errors.New("config handle is required")
	}
	if config.Runner == nil {
		return nil, errors.New("extension runner is required")
	}
	if config.MaxResultPages < 0 {
		return nil, errors.New("max_result_pages must not be negative")
	}
	if config.MaxExecutionDuration < 0 {
		return nil, errors.New("max_execution_duration must not be negative")
	}
	if err := validateReservedConfigKeys(config); err != nil {
		return nil, err
	}
	contract, err := SDKContract(config.Manifest)
	if err != nil {
		return nil, err
	}
	clock := config.Clock
	if clock == nil {
		clock = time.Now
	}
	grants := append([]component.ProducerGrant(nil), config.Grants...)
	liveGrants := config.LiveGrants
	if liveGrants == nil {
		liveGrants = func() ([]component.ProducerGrant, error) { return grants, nil }
	}
	resultRecorder, _ := config.StatusRecorder.(ResultRecorder)
	replayer := config.TelemetryReplayer
	if replayer == nil {
		replayer = NewTelemetryReplayer(nil)
	}
	collectorKinds := make(map[scope.CollectorKind]struct{}, len(config.Manifest.Spec.CollectorKinds))
	for _, kind := range config.Manifest.Spec.CollectorKinds {
		collectorKinds[scope.CollectorKind(kind)] = struct{}{}
	}
	return &Source{
		manifest:              config.Manifest,
		collectorInstanceID:   instanceID,
		scopeKind:             config.ScopeKind,
		configHandle:          strings.TrimSpace(config.ConfigHandle),
		config:                cloneConfig(config.Config),
		contract:              contract,
		validator:             sdkcollector.NewValidator(contract),
		payloadSchemas:        PayloadSchemasForManifest(config.Manifest),
		runner:                config.Runner,
		statusRecorder:        config.StatusRecorder,
		tokenProvider:         config.TokenProvider,
		resultRecorder:        resultRecorder,
		clock:                 clock,
		collectorKinds:        collectorKinds,
		liveGrants:            liveGrants,
		grantObserver:         config.GrantObserver,
		maxPages:              config.MaxResultPages,
		maxExecutionDuration:  config.MaxExecutionDuration,
		outcomeRecorder:       config.ClaimOutcomeRecorder,
		commitPolicy:          config.ClaimCommitPolicy,
		carryForward:          config.AWSCarryForward,
		instruments:           config.Instruments,
		pendingOutcomes:       newPendingClaimOutcomes(),
		pendingNVD:            newPendingNVDWindowClaims(),
		scopeQueryResolver:    config.ScopeQueryResolver,
		derivedTargetResolver: config.DerivedTargetResolver,
		scopeCursorStore:      config.ScopeCursorStore,
		tracer:                config.Tracer,
		telemetryReplayer:     replayer,
		quotaOverride:         config.QuotaOverride,
	}, nil
}

// NextClaimed runs one extension claim and returns facts for ClaimedService.
// On every exit path, after the outcome is decided, it reports one
// ClaimOutcome to a configured ClaimOutcomeRecorder and then one ResultRecord
// to a configured ResultRecorder, so the ResultRecord reflects a claim the
// outcome recorder failed.
func (s *Source) NextClaimed(
	ctx context.Context,
	item workflow.WorkItem,
) (collector.CollectedGeneration, bool, error) {
	attemptedAt := s.clock().UTC()
	// A claim starts a new attempt: drop a post-commit settlement an earlier
	// attempt of this item stashed but never committed, so the commit hook of
	// this attempt (which runs for an unchanged result too, with no policy
	// decision) cannot settle it as a commit that did not happen.
	if settler, ok := s.commitPolicy.(ClaimCommitSettler); ok {
		settler.DiscardClaimSettlement(item)
	}
	var relay claimRelay
	s.pendingNVD.drop(item)
	collected, ok, result, origin, err := s.nextClaimed(ctx, item, &relay)
	collected, ok, origin, err = s.recordClaimOutcome(ctx, item, attemptedAt, collected, ok, result, origin, err)
	s.recordResult(ctx, item, result, origin, err, relay)
	s.observeNVDWindowClaim(ctx, item, attemptedAt, collected, result, ok, err)
	return collected, ok, err
}

// nextClaimed decides one claim. It also returns the SDK result and who
// decided the outcome, so NextClaimed can report the final state.
func (s *Source) nextClaimed(
	ctx context.Context,
	item workflow.WorkItem,
	relay *claimRelay,
) (collector.CollectedGeneration, bool, sdkcollector.Result, ResultOrigin, error) {
	if err := s.validateWorkItem(item); err != nil {
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
			class:    FailureClassInvalidClaim,
			terminal: true,
			cause:    err,
		}
	}
	// A dispatch-granted lease already past at launch must never reach
	// the satellite: forking with an expired run context dies stillborn
	// (a context-deadline wall in centiseconds recorded as
	// launch_failure) while the claim plane should simply retry the
	// claim (eshu-hq/eshu#11085 H1). The refusal keeps the retryable
	// launch_failure class; only the cause is distinct from a forked
	// satellite failure. It sits before request building so a dead
	// claim mints no token and resolves no scope transport. The
	// dispatch histogram already records this instant as zero remaining
	// (claimed_service_metrics.go), so no new instrument is needed.
	now := s.clock().UTC()
	if !item.LeaseExpiresAt.After(now) {
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
			class:  FailureClassLaunchFailure,
			reason: HostFailureReasonExpiredDispatchLease,
			cause: fmt.Errorf(
				"%w: refusing satellite launch (expired_by_seconds=%.3f)",
				ErrDispatchLeaseExpired,
				now.Sub(item.LeaseExpiresAt).Seconds(),
			),
		}
	}
	if isSecurityAlertRetirement(item) {
		return s.fulfillSecurityAlertRetirement(ctx, item, now)
	}
	deadline, usedMaxExec := s.executionDeadline(ctx, item, now)
	request, cursorLookup, err := s.buildRequestWithDeadline(ctx, item, deadline)
	if err != nil {
		if errors.Is(err, collector.ErrSlotScopeTransport) {
			// Fail-closed transport semantics: the run row is
			// missing or its entry is unusable, so the satellite
			// never launches and the claim plane never retries,
			// because retry cannot produce queries for a run row
			// that has none.
			return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
				class:    FailureClassInvalidClaim,
				terminal: true,
				cause:    err,
			}
		}
		// A store-transport fault (connection reset, statement
		// timeout, any other DB error) fails retryable as a host-side
		// launch failure so the claim plane retries the claim
		// (eshu-hq/eshu#9730).
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
			class: FailureClassLaunchFailure,
			cause: err,
		}
	}
	if s.tokenProvider != nil && (hostMintOptedIn(request.Config, item.ScopeID) || (s.derivedTargetResolver != nil && derivedTargetNeedsHostMint(request.Config, item.ScopeID))) {
		// Mint before launch for a static target that opts in via
		// auth_mode host_minted (eshu-hq/eshu#10483), and for any claim
		// carrying a host-resolved derived target: static config can not
		// forge that key, so its presence is the resolver's doing. A
		// denial fails the claim terminal without ever starting the
		// satellite, and the key never leaves the host. Any other claim
		// keeps the static path with the provider never consulted.
		token, err := s.mintHostToken(ctx, item)
		if err != nil {
			return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, err
		}
		injected, err := injectHostToken(request.Config, token, item.ScopeID)
		if err != nil {
			return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, err
		}
		request.Config = injected
	}
	runCtx, cancel := withExecutionDeadline(ctx, request.Claim.Deadline, usedMaxExec)
	defer cancel()

	runStartedAt := s.clock().UTC()
	result, cursorUpdate, err := s.runClaim(runCtx, request, relay)
	if err != nil {
		elapsed := max(s.clock().UTC().Sub(runStartedAt), 0)
		if abortFailure, aborted := s.classifyExecutionAbort(ctx, runCtx, item, elapsed, err); aborted {
			return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, abortFailure
		}
		s.observeSingleCallCursorRejection(ctx, item.CollectorKind, err)
		var failure extensionFailure
		if errors.As(err, &failure) {
			return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, failure
		}
		// The legacy single-call path surfaces raw runner errors; they stay
		// launch failures exactly as before pagination existed.
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
			class: FailureClassLaunchFailure,
			cause: err,
		}
	}
	if err := s.enforceResultFactQuota(ctx, item, result); err != nil {
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, err
	}
	if err := s.validateResult(ctx, request, result); err != nil {
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, err
	}
	s.telemetryReplayer.Replay(ctx, result.Telemetry)
	if err := s.recordStatuses(ctx, item, result); err != nil {
		return collector.CollectedGeneration{}, false, sdkcollector.Result{}, ResultOriginHost, extensionFailure{
			class: FailureClassStatusRecord,
			cause: err,
		}
	}
	collected, ok, err := s.resolveResult(ctx, item, result, s.derivedCommitSHA(request), cursorLookup, cursorUpdate)
	return collected, ok, result, ResultOriginSDK, err
}

// runClaim executes one claim through the satellite. Runners with paged
// support reassemble every continuation page into one result; all other
// runners keep the legacy single-call path, which fails closed on a page
// envelope because it has no way to fetch the later pages. The check sits here
// as well as in decodeSDKResult because a Runner need not use that decoder.
func (s *Source) runClaim(ctx context.Context, request Request, relay *claimRelay) (res sdkcollector.Result, cursor *ScopeCursorUpdate, err error) {
	ctx, span := s.startRunClaimSpan(ctx, request)
	defer func() { finishRunClaimSpan(span, err) }()
	if paged, ok := s.runner.(PagedRunner); ok {
		return s.collectPagesWithCursor(ctx, paged, request, relay)
	}
	result, err := s.runner.RunCollector(ctx, request)
	if err != nil {
		return sdkcollector.Result{}, nil, err
	}
	if err := rejectPageEnvelope(result); err != nil {
		return sdkcollector.Result{}, nil, err
	}
	return result, nil, nil
}

// resolveResult maps a validated SDK result state to the ClaimedService
// outcome. sourceCommitSHA is stamped on any generation it collects.
func (s *Source) resolveResult(
	ctx context.Context,
	item workflow.WorkItem,
	result sdkcollector.Result,
	sourceCommitSHA string,
	cursorLookup scopeCursorLookup,
	cursor *ScopeCursorUpdate,
) (collector.CollectedGeneration, bool, error) {
	switch result.State {
	case sdkcollector.ResultRetryable:
		if err := s.rejectFailureScopeCursor(ctx, item, cursor); err != nil {
			return collector.CollectedGeneration{}, false, err
		}
		return collector.CollectedGeneration{}, false, extensionFailure{
			class:      failureClassFromStatus(result, "retryable"),
			retryAfter: retryAfterFromStatuses(result),
			cause:      errors.New("extension requested retryable result"),
		}
	case sdkcollector.ResultTerminal:
		if err := s.rejectFailureScopeCursor(ctx, item, cursor); err != nil {
			return collector.CollectedGeneration{}, false, err
		}
		return collector.CollectedGeneration{}, false, extensionFailure{
			class:    failureClassFromStatus(result, "terminal"),
			terminal: true,
			cause:    errors.New("extension requested terminal result"),
		}
	case sdkcollector.ResultUnchanged:
		collected := s.collectedGeneration(item, result, nil, sourceCommitSHA)
		collected.Unchanged = true
		s.armUnchangedScopeCursorWriter(ctx, item, result, cursorLookup, cursor, &collected)
		return collected, true, nil
	default:
		// AWS carry-forward (#12471) appends before the generation is built,
		// so the freshness hint and the successor guard cover carried rows.
		envelopes, carryWriter, err := s.carryAWSForward(ctx, item, s.envelopesForResult(item, result))
		if err != nil {
			return collector.CollectedGeneration{}, false, err
		}
		collected := s.collectedGeneration(item, result, envelopes, sourceCommitSHA)
		// The commit policy owns cursor arming and write-once for the
		// scope families it handles (#10037). A refusal fails the claim
		// before anything commits; the buffered fact channel is dropped
		// with the collected generation.
		if err := s.applyCommitPolicy(item, result.Generation.ObservedAt, envelopes, &collected); err != nil {
			return collector.CollectedGeneration{}, false, err
		}
		collected.StateWriter = chainStateWriters(carryWriter, collected.StateWriter)
		s.armCollectedScopeCursorWriter(ctx, item, result, cursorLookup, cursor, &collected)
		return collected, true, nil
	}
}

func (s *Source) validateWorkItem(item workflow.WorkItem) error {
	if err := item.Validate(); err != nil {
		return err
	}
	if item.Status != workflow.WorkItemStatusClaimed {
		return fmt.Errorf("work item status %q must be claimed", item.Status)
	}
	if item.CollectorInstanceID != s.collectorInstanceID {
		return fmt.Errorf(
			"work item collector_instance_id %q does not match extension instance %q",
			item.CollectorInstanceID,
			s.collectorInstanceID,
		)
	}
	if _, ok := s.collectorKinds[item.CollectorKind]; !ok {
		return fmt.Errorf("component %q cannot collect kind %q", s.manifest.Metadata.ID, item.CollectorKind)
	}
	if item.AttemptCount < 1 {
		return fmt.Errorf("attempt_count must be >= 1 after claim")
	}
	if item.CurrentFencingToken <= 0 {
		return fmt.Errorf("current_fencing_token must be positive")
	}
	if item.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("lease_expires_at must not be zero")
	}
	return nil
}

func (s *Source) validateResult(ctx context.Context, request Request, result sdkcollector.Result) error {
	if _, err := s.validator.ValidateResult(result); err != nil {
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    err,
		}
	}
	if err := ValidateBoundedStatuses(result); err != nil {
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    err,
		}
	}
	if err := validateReturnedClaim(request.Claim, result.Claim); err != nil {
		return extensionFailure{
			class:    FailureClassIdentityMismatch,
			terminal: true,
			cause:    err,
		}
	}
	if err := s.validatePayloadSchemas(result); err != nil {
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    err,
		}
	}
	if err := s.validateGrantCoverage(ctx, result); err != nil {
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    err,
		}
	}
	return nil
}

// validateGrantCoverage rechecks core-issued producer authorization on every
// emission against the live grant set, so a grant revoked after activation
// fails the next result closed instead of emitting under a dead
// authorization. Kinds that are not core-owned need no grant. An unreadable
// grant set denies core-owned kinds (fail closed) and is reported as such.
//
// It is also the owning decision site for the emission-stage grant signal
// (#6726): one decision is reported per distinct core-owned kind in the
// result on allow, and one on the first deny (which returns), so a result is
// never counted twice. The hot path adds only a nil check when no observer is
// configured and no core lookup beyond the authorization it already ran.
func (s *Source) validateGrantCoverage(ctx context.Context, result sdkcollector.Result) error {
	grants, readErr := s.liveGrants()
	if readErr != nil {
		grants = nil
	}
	now := s.clock()
	var seenBuf [4]string
	seen := seenBuf[:0]
	for _, fact := range result.Facts {
		allowed, governed := component.EvaluateEmission(
			grants,
			s.manifest.Metadata.ID,
			s.manifest.Metadata.Version,
			fact.Kind,
			fact.SchemaVersion,
			s.manifest.Spec.CollectorKinds,
			now,
		)
		if allowed {
			if governed && s.grantObserver != nil {
				seen = s.observeEmissionAllow(ctx, fact.Kind, seen)
			}
			continue
		}
		if s.grantObserver != nil {
			s.observeEmissionDeny(ctx, grants, readErr, fact, now)
		}
		return fmt.Errorf(
			"fact kind %q is core-owned by Eshu and has no live producer grant for %q version %q",
			fact.Kind, s.manifest.Metadata.ID, s.manifest.Metadata.Version,
		)
	}
	return nil
}

// observeEmissionAllow reports one allow per distinct kind, tracking reported
// kinds in seen (a stack-backed slice for the common few-kind result).
func (s *Source) observeEmissionAllow(ctx context.Context, kind string, seen []string) []string {
	trimmed := strings.TrimSpace(kind)
	for _, reported := range seen {
		if reported == trimmed {
			return seen
		}
	}
	s.grantObserver.ObserveGrantDecision(ctx, component.GrantDecision{
		Stage:      component.GrantStageEmission,
		Allowed:    true,
		Reason:     component.GrantReasonGranted,
		ProducerID: s.manifest.Metadata.ID,
		Version:    s.manifest.Metadata.Version,
		Kind:       trimmed,
	})
	return append(seen, trimmed)
}

// observeEmissionDeny reports the deny for the fact that failed the recheck.
// Classification runs only here, on the cold deny path.
func (s *Source) observeEmissionDeny(
	ctx context.Context,
	grants []component.ProducerGrant,
	readErr error,
	fact sdkcollector.Fact,
	now time.Time,
) {
	reason := component.GrantReasonGrantsUnreadable
	if readErr == nil {
		reason = component.ClassifyEmission(
			grants,
			s.manifest.Metadata.ID,
			s.manifest.Metadata.Version,
			fact.Kind,
			fact.SchemaVersion,
			s.manifest.Spec.CollectorKinds,
			now,
		)
	}
	s.grantObserver.ObserveGrantDecision(ctx, component.GrantDecision{
		Stage:      component.GrantStageEmission,
		Allowed:    false,
		Reason:     reason,
		ProducerID: s.manifest.Metadata.ID,
		Version:    s.manifest.Metadata.Version,
		Kind:       strings.TrimSpace(fact.Kind),
	})
}
