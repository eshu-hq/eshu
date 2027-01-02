// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/runtime/replay"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	"go.opentelemetry.io/otel/trace"
)

// Request is the bounded JSON document passed to an extension process.
type Request struct {
	ProtocolVersion string                `json:"protocol_version"`
	Claim           sdkcollector.Claim    `json:"claim"`
	Contract        sdkcollector.Contract `json:"contract"`
	Config          map[string]any        `json:"config,omitempty"`
	// Continuation carries the resume cursor on collector-sdk/v1alpha3
	// continuation calls. It is absent on the first call (which stays
	// byte-identical to the legacy request) and on every call to a
	// satellite that never paginates, so older satellites never observe it.
	//
	// W3C Trace Context is propagated exclusively via TRACEPARENT/TRACESTATE
	// environment variables (not on the wire JSON Request) so pre-v0.5.0
	// satellites that decode Request with DisallowUnknownFields() remain
	// strictly backwards-compatible across all protocol versions.
	Continuation *PageContinuation `json:"continuation,omitempty"`
}

// Runner executes one extension invocation for an already-claimed work item.
type Runner interface {
	RunCollector(context.Context, Request) (sdkcollector.Result, error)
}

// StatusRecorder records validated SDK status records at the host boundary.
type StatusRecorder interface {
	RecordExtensionStatus(context.Context, StatusRecord) error
}

// StatusRecord is a bounded host-owned copy of one SDK status record.
type StatusRecord struct {
	ComponentID       string
	InstanceID        string
	CollectorKind     string
	SourceSystem      string
	ScopeID           string
	WorkItemID        string
	GenerationID      string
	State             sdkcollector.ResultState
	Class             sdkcollector.StatusClass
	FailureClass      string
	RetryAfterSeconds int
	Partial           bool
	WarningCount      int
	FactCount         int
	SourceLatencyMS   int
	ObservedAt        time.Time
}

// ResultRecorder is an optional extension of StatusRecorder. When the
// configured StatusRecorder also implements it, the Source reports exactly one
// ResultRecord per NextClaimed call, for every final state: SDK results
// (complete, unchanged, partial, retryable, terminal) and host verdicts
// (invalid claim, launch failure, invalid result, identity mismatch, status
// record failure, source-state record failure). It cannot fail the claim.
type ResultRecorder interface {
	RecordExtensionResult(context.Context, ResultRecord)
}

// ResultOrigin says who decided a claim result's outcome.
type ResultOrigin string

const (
	// ResultOriginSDK marks a result the SDK validator accepted; its state
	// and status counts come from the extension.
	ResultOriginSDK ResultOrigin = "sdk"
	// ResultOriginHost marks a host verdict on the claim or result. Its
	// failure class is a FailureClass* constant, and it carries no status
	// counts, because an unvalidated result's statuses are not trusted.
	ResultOriginHost ResultOrigin = "host"
)

// ResultRecord is the bounded per-claim summary the Source reports. It carries
// no scope, instance, work item, generation, URL, or payload values by
// construction, so a recorder cannot leak them into labels or logs.
type ResultRecord struct {
	// CollectorKind is the claim's manifest-declared kind, or "unknown" when
	// the host rejected a claim whose kind the manifest does not declare.
	CollectorKind string
	Origin        ResultOrigin
	// State is the SDK result state, or for a host verdict the state
	// ClaimedService applies (terminal or retryable).
	State        sdkcollector.ResultState
	FailureClass string
	// FailureReason is the bounded closed host failure reason for ResultOriginHost
	// verdicts (HostFailureReason*); empty for validated SDK results.
	FailureReason string
	// LaunchExitCode is the non-zero subprocess exit code on a host launch
	// failure when the child exited non-zero; zero otherwise.
	LaunchExitCode int
	// LaunchStderrBytes is the bounded captured stderr byte count when a host
	// subprocess or OCI adapter failed; zero otherwise.
	LaunchStderrBytes int
	// LaunchElapsed is the measured wall-clock elapsed duration of a host
	// launch that aborted due to execution timeout, claim lease loss, or
	// cancellation; zero when unset or not applicable (#12854).
	LaunchElapsed time.Duration
	StatusCount   int
	FactCount     int
	WarningCount  int
	// SourceLatencyMS is the largest source_latency_ms across the statuses.
	SourceLatencyMS int
	Partial         bool
	// RetryAfter is the retry delay the extension requested, after the
	// MaxRetryAfterDelay cap; zero unless the result is retryable. It is
	// recorded before ClaimedService decides: ClaimedService applies
	// ClaimRetryDelayForAttempt (min(max(PollInterval*2^(attempt-1),
	// RetryAfter), 1h)) while attempts remain and no delay once the attempt
	// budget is spent (#10791, #12476), so this is the request, not the
	// applied delay.
	RetryAfter time.Duration
	// RetryAfterRequestedSeconds is the largest retry_after_seconds the
	// extension requested, before the cap.
	RetryAfterRequestedSeconds int
	// InputLimit is the allowlisted byte figures an SDK result's satellite
	// printed on stderr for an input_limit_exceeded claim; nil otherwise and
	// always nil for a host verdict (#9823). Numbers only.
	InputLimit *InputLimitFigures
	// Seed is the allowlisted NVD seed figures an SDK result's satellite
	// printed on stderr for a served window; nil otherwise and always nil
	// for a host verdict (#11387). Numbers only. It is the operator face of
	// the Bar1 recorded pair the ruling in eshu-hq/eshu#11386 tracks.
	Seed *SeedFigures
	// AWSReadTimings is the allowlisted per-service read timings and optional
	// Inspector v2 posture read figures an aws SDK result's satellite printed
	// on stderr; nil for non-aws claims, claims with no accepted timing
	// records, and always nil for a host verdict (#12630).
	AWSReadTimings *AWSReadTimings
}

// Config configures a Source for one component instance.
type Config struct {
	Manifest            component.Manifest
	CollectorInstanceID string
	ScopeKind           scope.ScopeKind
	ConfigHandle        string
	Config              map[string]any
	Runner              Runner
	StatusRecorder      StatusRecorder
	Clock               func() time.Time
	// TokenProvider, when set, mints one GitHub App installation token per
	// opted-in claim and injects it into the request config under
	// HostMintedGitHubTokenKey: a claim mints when its targets entry
	// carries auth_mode host_minted, or when it carries a host-resolved
	// derived target (eshu-hq/eshu#10483). The App private key stays
	// host-side: only the minted token crosses the stdio boundary. Nil,
	// or a static claim without the opt-in, preserves the static config
	// byte-identically (the token_env escape hatch).
	TokenProvider TokenProvider
	// Grants carries core-issued producer authorizations consulted when
	// the manifest declares core-owned fact kinds. Nil grants deny: a
	// core-owned declaration without a live grant fails Source construction
	// exactly as manifest validation without grant context rejects it.
	Grants []component.ProducerGrant
	// LiveGrants, when set, supplies the current grant set for every
	// emitted result so revocation during execution fails closed. When nil,
	// emission checks fall back to the construction-time Grants snapshot. A
	// non-nil error means the grant set could not be read: core-owned kinds
	// are denied fail-closed (reason grants_unreadable) rather than emitted
	// under unknown authorization.
	LiveGrants func() ([]component.ProducerGrant, error)
	// GrantObserver, when set, receives one producer-grant decision per
	// core-owned fact kind at activation (Source construction) and at every
	// emission recheck. Nil disables observation and costs one nil check.
	GrantObserver component.GrantObserver
	// MaxResultPages bounds how many satellite calls one claim may
	// reassemble when the satellite paginates. Zero selects
	// DefaultMaxResultPages; negative fails Source construction. It never
	// trims facts: breaching it fails the claim terminal naming the bound.
	MaxResultPages int
	// MaxExecutionDuration bounds the total wall-clock execution ceiling for
	// one claimed satellite run, decoupled from the short dispatch-time claim
	// lease TTL that ClaimedService renews via background heartbeats (#12854).
	// When positive, the host sets Request.Claim.Deadline and the runner
	// context deadline to now + MaxExecutionDuration (clamped to any tighter
	// parent context deadline). Zero preserves legacy behavior (bounding by
	// item.LeaseExpiresAt); negative fails Source construction.
	MaxExecutionDuration time.Duration
	// ScopeQueryResolver, when set, delivers the run's requested_scope_set
	// entry for each claimed work item onto the satellite claim
	// (eshu-hq/eshu#9432 for queries, eshu-hq/eshu#9876 for CVE ids). Nil
	// means no transport: claims carry no scope queries or CVE ids and
	// sharded scopes keep their fail-closed behavior. A resolver error
	// wrapping collector.ErrSlotScopeTransport fails the claim terminal
	// with FailureClassInvalidClaim before the satellite launches; any
	// other resolver error (a store-transport fault) fails it retryable
	// with FailureClassLaunchFailure (eshu-hq/eshu#9730).
	ScopeQueryResolver collector.ScopeQueryResolver
	// DerivedTargetResolver, when set, delivers a derived scope's target on
	// the claim's config under HostDerivedTargetKey. Nil adds nothing.
	DerivedTargetResolver DerivedTargetResolver
	// ClaimOutcomeRecorder, when set, receives every claim outcome and, for
	// completed claims, the post-commit confirmation (#9420). The host sets
	// it only for collector kinds with host-owned source state; nil costs one
	// nil check per claim.
	ClaimOutcomeRecorder ClaimOutcomeRecorder
	// ClaimCommitPolicy, when set, decides commit-transaction state for
	// collected generations it owns (#10037): a state writer and
	// write-once. The host sets it only for kinds with host-owned cursor
	// state; nil costs one nil check per claim, and a GHSA window claim
	// then fails retryable unarmed rather than committing cursorless.
	ClaimCommitPolicy ClaimCommitPolicy
	// Instruments, when set, receives the NVD window transport-labeled
	// claim signals (eshu-hq/eshu#11287). Nil disables the seam and costs
	// one nil check per NVD window claim.
	Instruments *telemetry.Instruments
	// AWSCarryForward, when set, carries predecessor rows for AWS services
	// whose loader failed transiently into the claim's own commit stream
	// and arms their source verification (#12471). The host sets it only
	// for the aws collector kind; nil costs one nil check per claim.
	AWSCarryForward *awscarry.Carrier
	// ScopeCursorStore, when set, loads per-scope durable cursors before
	// satellite launch (injecting Request.Config[HostScopeCursorKey] on hit)
	// and arms atomic compare-and-advance or unchanged touch writers when an
	// opted-in satellite returns a top-level "cursor" update or an unchanged
	// result over a stored cursor. Nil disables generic cursor lookup and
	// commit arming.
	ScopeCursorStore ScopeCursorStore
	// Tracer, when set, starts the extensionhost.run_claim execution span
	// around satellite invocation. Nil falls back to otel.Tracer("eshu/extensionhost").
	Tracer trace.Tracer
	// TelemetryReplayer, when set, replays validated sdkcollector.Result.Telemetry
	// deltas into core's cumulative MeterProvider. Nil defaults to a replayer
	// backed by otel.GetMeterProvider().Meter(CollectorTelemetryMeterName).
	TelemetryReplayer *replay.Replayer
	// QuotaOverride is the operator facts-per-generation bound. A set
	// MaxFactsPerGeneration wins over the manifest declaration
	// (component.Quota.Resolve). The zero value keeps the manifest bound.
	QuotaOverride component.Quota
}

// Source implements collector.ClaimedSource for collector SDK extensions.
type Source struct {
	manifest            component.Manifest
	collectorInstanceID string
	scopeKind           scope.ScopeKind
	configHandle        string
	config              map[string]any
	contract            sdkcollector.Contract
	validator           sdkcollector.Validator
	payloadSchemas      map[string]json.RawMessage
	runner              Runner
	statusRecorder      StatusRecorder
	// tokenProvider mints the per-claim host token; nil keeps the static
	// config path.
	tokenProvider TokenProvider
	// resultRecorder is statusRecorder when it also implements
	// ResultRecorder, resolved once at construction; nil otherwise.
	resultRecorder ResultRecorder
	clock          func() time.Time
	collectorKinds map[scope.CollectorKind]struct{}
	// liveGrants supplies the current producer-grant set for every emission
	// so revocation during execution fails closed. It defaults to the
	// construction-time Grants snapshot.
	liveGrants func() ([]component.ProducerGrant, error)
	// grantObserver receives grant decisions; nil disables observation.
	grantObserver component.GrantObserver
	// maxPages bounds paged reassembly; zero means DefaultMaxResultPages.
	maxPages int
	// maxExecutionDuration bounds one claimed satellite run; zero keeps
	// legacy item.LeaseExpiresAt bounding (#12854).
	maxExecutionDuration time.Duration
	// scopeQueryResolver delivers claim transport; nil disables it.
	scopeQueryResolver    collector.ScopeQueryResolver
	derivedTargetResolver DerivedTargetResolver
	// outcomeRecorder receives claim outcomes; nil disables the seam.
	outcomeRecorder ClaimOutcomeRecorder
	// commitPolicy decides commit-transaction state; nil disables the seam.
	commitPolicy ClaimCommitPolicy
	// pendingOutcomes holds completed outcomes until the commit hook fires.
	pendingOutcomes *pendingClaimOutcomes
	// instruments receives NVD window transport-labeled claim signals;
	// nil disables the seam.
	instruments *telemetry.Instruments
	// pendingNVD holds completed NVD window observations until the commit
	// hook fires.
	pendingNVD *pendingNVDWindowClaims
	// carryForward decides AWS transient carry-forward; nil disables it.
	carryForward *awscarry.Carrier
	// scopeCursorStore loads and commits generic per-scope collector cursors;
	// nil disables the seam.
	scopeCursorStore ScopeCursorStore
	// tracer starts the extensionhost.run_claim span; nil uses global tracer.
	tracer trace.Tracer
	// telemetryReplayer replays validated Result.Telemetry deltas into core's
	// cumulative MeterProvider.
	telemetryReplayer *replay.Replayer
	// quotaOverride is the operator facts-per-generation bound applied
	// through component.Quota.Resolve at emission.
	quotaOverride component.Quota
}
