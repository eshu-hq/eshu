// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claimplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// defaultClaimPlaneMaxResponseBytes bounds one claim-plane HTTP response body (16 MiB).
const defaultClaimPlaneMaxResponseBytes int64 = 16 << 20

// ClaimPlaneClient implements workflow.ControlStore over the versioned workflow.v1
// HTTP protocol served by eshu-workflow, with wire types declared locally so
// this package takes no dependency on the satellite module. It covers claim,
// pacing, control (claim_plane_control_client.go), and read/report
// (claim_plane_read_client.go) routes. Collectors construct it via
// go/internal/collector/claim/store when ESHU_WORKFLOW_CLAIM_PLANE_URL is set.
type ClaimPlaneClient struct {
	baseURL          string
	httpClient       *http.Client
	maxResponseBytes int64

	// Observe, when set, receives one call per request with the protocol
	// operation, its classified outcome, and the round-trip duration. The
	// package stays free of telemetry imports; the wiring layer binds this
	// hook to metrics. Set it before the client is shared across goroutines.
	Observe ClaimPlaneObserver
}

// NewClaimPlaneClient dials the claim-plane server at baseURL (scheme and
// host, no trailing path). A nil httpClient uses http.DefaultClient.
func NewClaimPlaneClient(baseURL string, httpClient *http.Client) *ClaimPlaneClient {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &ClaimPlaneClient{baseURL: strings.TrimRight(baseURL, "/"), httpClient: httpClient}
}

// claimPlaneEnvelope is the protocol error body.
type claimPlaneEnvelope struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	RetryAfterSeconds int64  `json:"retry_after_seconds,omitempty"`
}

// workflow.Claim-path wire shapes and their validated converters live in
// claim_plane_wire.go: the only path from protocol JSON into domain types.

// post encodes body as JSON, posts it to the operation path with the
// protocol version header, and decodes a 200 into out. A protocol error
// status decodes the envelope and maps it to a caller error. Every call
// reports exactly one outcome to Observe when it is set.
func (c *ClaimPlaneClient) post(
	ctx context.Context,
	operation, path string,
	body, out any,
) error {
	started := time.Now()
	outcome, err := c.roundTrip(ctx, operation, path, body, out)
	if c.Observe != nil {
		c.Observe(ctx, operation, outcome, time.Since(started))
	}
	return err
}

// postClassified posts like post, but classify may replace the outcome
// before the single Observe call. Classification runs only on a decoded
// success and may inspect and adjust the decoded response; returning ""
// keeps the round-trip outcome. Exactly one observation is still
// reported per request.
func (c *ClaimPlaneClient) postClassified(
	ctx context.Context,
	operation, path string,
	body, out any,
	classify func() ClaimPlaneOutcome,
) error {
	started := time.Now()
	outcome, err := c.roundTrip(ctx, operation, path, body, out)
	if err == nil {
		if adjusted := classify(); adjusted != "" {
			outcome = adjusted
		}
	}
	if c.Observe != nil {
		c.Observe(ctx, operation, outcome, time.Since(started))
	}
	return err
}

// roundTrip performs one protocol request and classifies its outcome.
func (c *ClaimPlaneClient) roundTrip(
	ctx context.Context,
	operation, path string,
	body, out any,
) (ClaimPlaneOutcome, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return ClaimPlaneOutcomeRequestError, fmt.Errorf("claim-plane %s: marshal: %w", operation, err)
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, reader)
	if err != nil {
		return ClaimPlaneOutcomeRequestError, fmt.Errorf("claim-plane %s: request: %w", operation, err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Workflow-Protocol-Version", "1")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return transportOutcome(err), fmt.Errorf("claim-plane %s: do: %w", operation, err)
	}
	defer func() { _ = response.Body.Close() }()
	maxBytes := c.maxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultClaimPlaneMaxResponseBytes
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return transportOutcome(err), fmt.Errorf("claim-plane %s: read: %w", operation, err)
	}
	if int64(len(raw)) > maxBytes {
		return ClaimPlaneOutcomeDecodeError, fmt.Errorf("claim-plane %s: response body exceeded %d bytes", operation, maxBytes)
	}
	if response.StatusCode != http.StatusOK {
		var envelope claimPlaneEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return ClaimPlaneOutcomeServerError,
				fmt.Errorf("claim-plane %s: status %d (undecodable body)", operation, response.StatusCode)
		}
		return envelopeOutcome(envelope.Code), claimPlaneMapError(operation, envelope)
	}
	if out == nil {
		return ClaimPlaneOutcomeOK, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ClaimPlaneOutcomeDecodeError, fmt.Errorf("claim-plane %s: decode: %w", operation, err)
	}
	return ClaimPlaneOutcomeOK, nil
}

// claimPlaneError is the typed protocol-envelope error from the post path.
// It carries the envelope Code so callers can branch on the protocol cause
// instead of substring-matching the rendered message: a future not_found
// phrase from another cause must not read as idle.
type claimPlaneError struct {
	operation string
	code      string
	message   string
	wrapped   error
}

// Error implements error. The rendering preserves the historical
// claimPlaneMapError strings so existing log scrapers keep matching.
func (e *claimPlaneError) Error() string {
	switch e.code {
	case "stale_fence", "lease_expired", "claim_conflict":
		return fmt.Sprintf("claim-plane %s: %s: %s", e.operation, workflow.ErrClaimRejected, e.message)
	case "not_found":
		return fmt.Sprintf("claim-plane %s: not found: %s", e.operation, e.message)
	case "paced":
		return fmt.Sprintf("claim-plane %s: paced: %s", e.operation, e.message)
	case "invalid", "version_mismatch":
		return fmt.Sprintf("claim-plane %s: invalid: %s", e.operation, e.message)
	default:
		return fmt.Sprintf("claim-plane %s: server error: %s", e.operation, e.message)
	}
}

// Unwrap exposes workflow.ErrClaimRejected for fenced-away epochs so callers keep the
// in-tree contract via errors.Is: drop the stale item and keep polling.
func (e *claimPlaneError) Unwrap() error {
	return e.wrapped
}

// claimPlaneMapError maps a protocol envelope to a caller error.
// Fenced-away epochs collapse to workflow.ErrClaimRejected so callers keep the
// in-tree contract: drop the stale item and keep polling. workflow.Run-status
// not_found envelopes wrap workflow.ErrRunNotFound so claim-plane run readers
// classify missing runs identically to the core Postgres store.
func claimPlaneMapError(operation string, envelope claimPlaneEnvelope) error {
	err := &claimPlaneError{operation: operation, code: envelope.Code, message: envelope.Message}
	switch envelope.Code {
	case "stale_fence", "lease_expired", "claim_conflict":
		err.wrapped = workflow.ErrClaimRejected
	case "not_found":
		if operation == "GetRunStatus" || operation == "GetRunCompleteness" {
			err.wrapped = workflow.ErrRunNotFound
		}
	}
	return err
}

// ClaimPlaneErrorCode returns the workflow.v1 envelope code (for example
// "stale_fence", "not_found", or "internal") carried by an error from a
// ClaimPlaneClient call, through any %w wrapping. It returns "" when the
// error did not come from a decoded protocol envelope, which is how callers
// tell a transport or decode failure (retryable, the server may never have
// seen the request) from a protocol refusal. The #9376 commit fence uses it
// to classify a PinClaimForCommit failure without matching message text.
func ClaimPlaneErrorCode(err error) string {
	var planeErr *claimPlaneError
	if errors.As(err, &planeErr) {
		return planeErr.code
	}
	return ""
}

// claimPlaneMutation is the fenced mutation argument wire shape.
type claimPlaneMutation struct {
	WorkItemID               string    `json:"work_item_id"`
	ClaimID                  string    `json:"claim_id"`
	FencingToken             int64     `json:"fencing_token"`
	OwnerID                  string    `json:"owner_id"`
	ObservedAt               time.Time `json:"observed_at"`
	LeaseDuration            int64     `json:"lease_duration_ns"`
	TenantID                 string    `json:"tenant_id,omitempty"`
	WorkspaceID              string    `json:"workspace_id,omitempty"`
	SubjectClass             string    `json:"subject_class,omitempty"`
	PolicyRevisionHash       string    `json:"policy_revision_hash,omitempty"`
	FailureClass             string    `json:"failure_class,omitempty"`
	FailureMessage           string    `json:"failure_message,omitempty"`
	FailureOperation         string    `json:"failure_operation,omitempty"`
	FailureStatusCode        int       `json:"failure_status_code,omitempty"`
	FailureTerminal          bool      `json:"failure_terminal,omitempty"`
	VisibleAt                time.Time `json:"visible_at,omitempty"`
	ResolvedScopeID          string    `json:"resolved_scope_id,omitempty"`
	ResolvedAcceptanceUnitID string    `json:"resolved_acceptance_unit_id,omitempty"`
	ResolvedSourceRunID      string    `json:"resolved_source_run_id,omitempty"`
	ResolvedGenerationID     string    `json:"resolved_generation_id,omitempty"`
}

func wireMutation(mutation workflow.ClaimMutation) claimPlaneMutation {
	return claimPlaneMutation{
		WorkItemID: mutation.WorkItemID, ClaimID: mutation.ClaimID,
		FencingToken: mutation.FencingToken, OwnerID: mutation.OwnerID,
		ObservedAt: mutation.ObservedAt, LeaseDuration: int64(mutation.LeaseDuration),
		TenantID: mutation.TenantID, WorkspaceID: mutation.WorkspaceID,
		SubjectClass: mutation.SubjectClass, PolicyRevisionHash: mutation.PolicyRevisionHash,
		FailureClass: mutation.FailureClass, FailureMessage: mutation.FailureMessage,
		FailureOperation: mutation.FailureOperation, FailureStatusCode: mutation.FailureStatusCode,
		FailureTerminal: mutation.FailureTerminal, VisibleAt: mutation.VisibleAt,
		ResolvedScopeID:          mutation.ResolvedScopeID,
		ResolvedAcceptanceUnitID: mutation.ResolvedAcceptanceUnitID,
		ResolvedSourceRunID:      mutation.ResolvedSourceRunID,
		ResolvedGenerationID:     mutation.ResolvedGenerationID,
	}
}

// ClaimNextEligible claims the next work item through the server. An idle
// queue reports (zero, zero, false, nil); a paced queue reports
// *workflow.ClaimPacingDeferral carrying the backoff, the same production type the
// runner backoff path matches, so a paced grant backs off instead of
// failing the run.
func (c *ClaimPlaneClient) ClaimNextEligible(
	ctx context.Context,
	selector workflow.ClaimSelector,
	now time.Time,
	leaseDuration time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	var response struct {
		Issued bool `json:"issued"`
		Grant  struct {
			WorkItem claimPlaneWireItem  `json:"work_item"`
			Claim    claimPlaneWireClaim `json:"claim"`
		} `json:"grant,omitempty"`
		Deferral struct {
			Signal     string `json:"signal"`
			Domain     string `json:"domain,omitempty"`
			RetryAfter int64  `json:"retry_after_ns"`
			Stuck      bool   `json:"stuck,omitempty"`
		} `json:"deferral,omitempty"`
	}
	unknownSignal := ""
	err := c.postClassified(ctx, "ClaimNext", "/workflow.v1/ClaimNext", map[string]any{
		"selector": map[string]any{
			"collector_kind":        string(selector.CollectorKind),
			"collector_instance_id": selector.CollectorInstanceID,
			"owner_id":              selector.OwnerID,
			"claim_id":              selector.ClaimID,
			"rotation_salt":         selector.RotationSalt,
		},
		"observed_at":  now.UTC(),
		"lease_ttl_ns": int64(leaseDuration),
	}, &response, func() ClaimPlaneOutcome {
		if response.Issued {
			return ""
		}
		signal, remapped, unknown := wirePacingSignal(response.Deferral.Signal)
		if !remapped {
			return ""
		}
		response.Deferral.Signal = string(signal)
		response.Deferral.Domain = ""
		unknownSignal = unknown
		return ClaimPlaneOutcomePacingSignalUnknown
	})
	if err != nil {
		var planeErr *claimPlaneError
		if errors.As(err, &planeErr) && planeErr.code == "not_found" {
			return workflow.WorkItem{}, workflow.Claim{}, false, nil
		}
		return workflow.WorkItem{}, workflow.Claim{}, false, err
	}
	if response.Issued {
		item, err := wireItemToWorkItem(response.Grant.WorkItem)
		if err != nil {
			return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim-plane ClaimNext: %w", err)
		}
		claim, err := wireClaimToClaim(response.Grant.Claim)
		if err != nil {
			return workflow.WorkItem{}, workflow.Claim{}, false, fmt.Errorf("claim-plane ClaimNext: %w", err)
		}
		return item, claim, true, nil
	}
	deferral := workflow.NewClaimPacingDeferral(
		workflow.ClaimPacingSignal(response.Deferral.Signal),
		response.Deferral.Domain,
		time.Duration(response.Deferral.RetryAfter),
		response.Deferral.Stuck,
		unknownSignal,
	)
	return workflow.WorkItem{}, workflow.Claim{}, false, &deferral
}

// mutate posts one fenced mutation to its operation path. A mutation whose
// failure operation is not a bounded token is rejected before any request:
// the hostile value must never reach the wire, either store, or a read
// plane (see ValidateClaimFailureOperation).
func (c *ClaimPlaneClient) mutate(
	ctx context.Context,
	operation, path string,
	mutation workflow.ClaimMutation,
) error {
	if err := validateMutationFailureOperation(mutation); err != nil {
		return fmt.Errorf("claim-plane %s: %w", operation, err)
	}
	var ack struct {
		OK bool `json:"ok"`
	}
	return c.post(ctx, operation, path, wireMutation(mutation), &ack)
}

// HeartbeatClaim extends the live epoch through the server.
func (c *ClaimPlaneClient) HeartbeatClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	return c.mutate(ctx, "HeartbeatClaim", "/workflow.v1/HeartbeatClaim", mutation)
}

// CompleteClaim completes the live epoch through the server.
func (c *ClaimPlaneClient) CompleteClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	return c.mutate(ctx, "CompleteClaim", "/workflow.v1/CompleteClaim", mutation)
}

// ReleaseClaim releases the live epoch through the server.
func (c *ClaimPlaneClient) ReleaseClaim(ctx context.Context, mutation workflow.ClaimMutation) error {
	return c.mutate(ctx, "ReleaseClaim", "/workflow.v1/ReleaseClaim", mutation)
}

// FailClaimRetryable fails the live epoch retryable through the server.
func (c *ClaimPlaneClient) FailClaimRetryable(ctx context.Context, mutation workflow.ClaimMutation) error {
	return c.mutate(ctx, "FailClaimRetryable", "/workflow.v1/FailClaimRetryable", mutation)
}

// FailClaimTerminal fails the live epoch terminal through the server.
func (c *ClaimPlaneClient) FailClaimTerminal(ctx context.Context, mutation workflow.ClaimMutation) error {
	return c.mutate(ctx, "FailClaimTerminal", "/workflow.v1/FailClaimTerminal", mutation)
}

// CheckClaimPacing probes the server pacing verdict for one family. The
// passed config is accepted for ClaimPacingChecker compatibility; the
// server enforces its own configured watermarks.
func (c *ClaimPlaneClient) CheckClaimPacing(
	ctx context.Context,
	selector workflow.ClaimSelector,
	_ workflow.ClaimPacingConfig,
	now time.Time,
) (workflow.ClaimPacingDecision, error) {
	var decision struct {
		Paced      bool   `json:"paced"`
		Signal     string `json:"signal,omitempty"`
		Domain     string `json:"domain,omitempty"`
		RetryAfter int64  `json:"retry_after_ns,omitempty"`
		Stuck      bool   `json:"stuck,omitempty"`
	}
	err := c.postClassified(ctx, "CheckClaimPacing", "/workflow.v1/CheckClaimPacing", map[string]any{
		"collector_kind":        string(selector.CollectorKind),
		"collector_instance_id": selector.CollectorInstanceID,
		"observed_at":           now.UTC(),
	}, &decision, func() ClaimPlaneOutcome {
		signal, remapped, _ := wirePacingSignal(decision.Signal)
		if !remapped {
			return ""
		}
		if !decision.Paced {
			// A signal without a directive carries no pacing: drop it
			// so no reader ever sees signal-without-paced, but still
			// count the remap.
			decision.Signal = ""
			return ClaimPlaneOutcomePacingSignalUnknown
		}
		decision.Signal = string(signal)
		decision.Domain = ""
		return ClaimPlaneOutcomePacingSignalUnknown
	})
	if err != nil {
		return workflow.ClaimPacingDecision{}, err
	}
	return workflow.ClaimPacingDecision{
		Paced:      decision.Paced,
		Signal:     workflow.ClaimPacingSignal(decision.Signal),
		Domain:     decision.Domain,
		RetryAfter: time.Duration(decision.RetryAfter),
		Stuck:      decision.Stuck,
	}, nil
}

// PinClaimForCommit pins a live claim for a fact commit and returns the
// commit id core stamps on the generation.
func (c *ClaimPlaneClient) PinClaimForCommit(
	ctx context.Context,
	claimID string,
	fencingToken int64,
	scopeID, sourceRunID, generationID string,
	commitDeadline time.Time,
) (string, error) {
	var response struct {
		Pinned   bool   `json:"pinned"`
		CommitID string `json:"commit_id"`
	}
	err := c.post(ctx, "ValidateAndPinClaimForCommit",
		"/workflow.v1/ValidateAndPinClaimForCommit", map[string]any{
			"claim_id":        claimID,
			"fencing_token":   fencingToken,
			"scope_id":        scopeID,
			"source_run_id":   sourceRunID,
			"generation_id":   generationID,
			"commit_deadline": commitDeadline.UTC(),
		}, &response)
	if err != nil {
		return "", err
	}
	if !response.Pinned {
		return "", fmt.Errorf("claim-plane PinClaimForCommit: server returned unpinned without error")
	}
	return response.CommitID, nil
}

// claimPlaneWireInstance mirrors one protocol collector instance.
type claimPlaneWireInstance struct {
	InstanceID     string    `json:"instance_id"`
	CollectorKind  string    `json:"collector_kind"`
	Mode           string    `json:"mode"`
	Enabled        bool      `json:"enabled"`
	Bootstrap      bool      `json:"bootstrap"`
	ClaimsEnabled  bool      `json:"claims_enabled"`
	DisplayName    string    `json:"display_name,omitempty"`
	Configuration  string    `json:"configuration,omitempty"`
	LastObservedAt time.Time `json:"last_observed_at,omitempty"`
	DeactivatedAt  time.Time `json:"deactivated_at,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ListCollectorInstances reads durable instances through the server.
func (c *ClaimPlaneClient) ListCollectorInstances(ctx context.Context) ([]workflow.CollectorInstance, error) {
	var response struct {
		Instances []claimPlaneWireInstance `json:"instances,omitempty"`
	}
	if err := c.post(ctx, "ListCollectorInstances",
		"/workflow.v1/ListCollectorInstances", nil, &response); err != nil {
		return nil, err
	}
	instances := make([]workflow.CollectorInstance, 0, len(response.Instances))
	for _, wire := range response.Instances {
		mode := workflow.CollectorMode(wire.Mode)
		if err := wireEnum("collector mode", mode); err != nil {
			return nil, fmt.Errorf("claim-plane ListCollectorInstances: %w", err)
		}
		instances = append(instances, workflow.CollectorInstance{
			InstanceID:    wire.InstanceID,
			CollectorKind: scope.CollectorKind(wire.CollectorKind),
			Mode:          mode, Enabled: wire.Enabled,
			Bootstrap: wire.Bootstrap, ClaimsEnabled: wire.ClaimsEnabled,
			DisplayName: wire.DisplayName, Configuration: wire.Configuration,
			LastObservedAt: wire.LastObservedAt, DeactivatedAt: wire.DeactivatedAt,
			CreatedAt: wire.CreatedAt, UpdatedAt: wire.UpdatedAt,
		})
	}
	return instances, nil
}

// The client satisfies the full durable store surface over HTTP.
var _ workflow.ControlStore = (*ClaimPlaneClient)(nil)
