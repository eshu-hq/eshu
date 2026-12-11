// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	awscatalog "github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	iamscanner "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/iam"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

// recordingCloudResourceNodeWriter captures the rows handed to the node writer
// so tests can assert on the exact materialization request.
type recordingCloudResourceNodeWriter struct {
	calls          int
	rows           []map[string]any
	evidenceSource string
	err            error
}

func (w *recordingCloudResourceNodeWriter) WriteCloudResourceNodes(
	_ context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	w.calls++
	w.rows = append(w.rows, rows...)
	w.evidenceSource = evidenceSource
	return w.err
}

func awsResourceEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: cloud.AWSResourceFactKind,
		Payload:  payload,
	}
}

func TestAWSResourceMaterializationRejectsMismatchedDomain(t *testing.T) {
	t.Parallel()

	handler := AWSResourceMaterializationHandler{
		FactLoader: &stubFactLoader{},
		NodeWriter: &recordingCloudResourceNodeWriter{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainSQLRelationshipMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error for mismatched domain")
	}
}

func TestAWSResourceMaterializationRequiresFactLoader(t *testing.T) {
	t.Parallel()

	handler := AWSResourceMaterializationHandler{
		NodeWriter: &recordingCloudResourceNodeWriter{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error when fact loader is nil")
	}
}

func TestAWSResourceMaterializationRequiresNodeWriter(t *testing.T) {
	t.Parallel()

	handler := AWSResourceMaterializationHandler{
		FactLoader: &stubFactLoader{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error when node writer is nil")
	}
}

func TestExtractCloudResourceNodeRowsEmptyInputReturnsNil(t *testing.T) {
	t.Parallel()

	if rows, _, err := ExtractCloudResourceNodeRows(nil); rows != nil {
		if err != nil {
			t.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
		}
		t.Fatalf("rows = %v, want nil", rows)
	}
}

func TestExtractCloudResourceNodeRowsBuildsStableUID(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_iam_role",
			"resource_id":   "arn:aws:iam::111122223333:role/app",
			"arn":           "arn:aws:iam::111122223333:role/app",
			"name":          "app",
			"state":         "active",
			"service_kind":  "iam",
			// UNSORTED, DUPLICATE, whitespace-padded, multi-element anchors: the
			// exact input that would produce a DIFFERENT projected value if the
			// uniqueSortedStrings normalization were dropped. The pre-typing
			// payloadStrings read trimmed, deduplicated, and sorted; the typed
			// decode returns the raw []string, so the reducer must re-apply that
			// normalization. This locks the byte-identity fix.
			"correlation_anchors": []any{"s3://bravo", "s3://alpha", "s3://alpha", " s3://charlie "},
		}),
	}

	rows, _, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}

	wantUID := cloudjoin.CloudResourceUID("111122223333", "us-east-1", "aws_iam_role", "arn:aws:iam::111122223333:role/app")
	if got := anyToString(rows[0]["uid"]); got != wantUID {
		t.Fatalf("uid = %q, want %q", got, wantUID)
	}
	if got := anyToString(rows[0]["arn"]); got != "arn:aws:iam::111122223333:role/app" {
		t.Fatalf("arn = %q", got)
	}
	if got := anyToString(rows[0]["resource_type"]); got != "aws_iam_role" {
		t.Fatalf("resource_type = %q", got)
	}
	anchors, ok := rows[0]["correlation_anchors"].([]string)
	if !ok {
		t.Fatalf("correlation_anchors type = %T, want []string", rows[0]["correlation_anchors"])
	}
	// EXACT sorted-deduped-trimmed output: duplicate "s3://alpha" collapsed,
	// " s3://charlie " trimmed, all three sorted. Fails if uniqueSortedStrings
	// is removed from the projection site.
	wantAnchors := []string{"s3://alpha", "s3://bravo", "s3://charlie"}
	if !reflect.DeepEqual(anchors, wantAnchors) {
		t.Fatalf("correlation_anchors = %#v, want %#v (sort/dedup/trim must be applied)", anchors, wantAnchors)
	}
}

func TestExtractCloudResourceNodeRowsSkipsNonResourceFacts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSRelationshipFactKind, Payload: map[string]any{"resource_id": "ignored"}},
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-123",
		}),
	}

	rows, _, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (relationship facts must be skipped)", len(rows))
	}
	if got := anyToString(rows[0]["resource_id"]); got != "vpc-123" {
		t.Fatalf("resource_id = %q, want vpc-123", got)
	}
}

func TestExtractCloudResourceNodeRowsDeduplicatesByUID(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"account_id":    "111122223333",
		"region":        "us-east-1",
		"resource_type": "aws_ec2_vpc",
		"resource_id":   "vpc-123",
		"name":          "main",
	}
	envelopes := []facts.Envelope{
		awsResourceEnvelope(payload),
		awsResourceEnvelope(payload),
	}

	rows, _, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (duplicate facts must converge on one node)", len(rows))
	}
}

func TestAWSResourceMaterializationHandleWritesNodes(t *testing.T) {
	t.Parallel()

	writer := &recordingCloudResourceNodeWriter{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-123",
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_iam_role",
			"resource_id":   "arn:aws:iam::111122223333:role/app",
			"arn":           "arn:aws:iam::111122223333:role/app",
		}),
	}}

	handler := AWSResourceMaterializationHandler{
		FactLoader: loader,
		NodeWriter: writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.calls != 1 {
		t.Fatalf("writer.calls = %d, want 1", writer.calls)
	}
	if len(writer.rows) != 2 {
		t.Fatalf("len(writer.rows) = %d, want 2", len(writer.rows))
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2", result.CanonicalWrites)
	}
	if writer.evidenceSource != awsResourceEvidenceSource {
		t.Fatalf("evidenceSource = %q, want %q", writer.evidenceSource, awsResourceEvidenceSource)
	}
}

// productiveAWSResourceGateHandler builds the two-node productive setup for
// the emit-gate tests.
func productiveAWSResourceGateHandler(graph *stubAffectedGraph) (AWSResourceMaterializationHandler, *recordingCloudResourceNodeWriter) {
	writer := &recordingCloudResourceNodeWriter{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-123",
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_iam_role",
			"resource_id":   "arn:aws:iam::111122223333:role/app",
			"arn":           "arn:aws:iam::111122223333:role/app",
		}),
	}}
	return AWSResourceMaterializationHandler{
		FactLoader:    loader,
		NodeWriter:    writer,
		AffectedGraph: graph,
	}, writer
}

func awsResourceGateIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-gate",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}
}

// TestAWSResourceMaterializationReportsAffectedRepos pins the #6785 emit
// gate: a productive run reports the affected-repo count for the refresh ACK.
func TestAWSResourceMaterializationReportsAffectedRepos(t *testing.T) {
	t.Parallel()

	handler, _ := productiveAWSResourceGateHandler(&stubAffectedGraph{
		rows: []map[string]any{{"repo_id": "r1"}},
	})
	result, err := handler.Handle(context.Background(), awsResourceGateIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2", result.CanonicalWrites)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Errorf("refresh_affected_repos = %v, want 1", got)
	}
}

// TestAWSResourceMaterializationGateErrorFailsOpen pins fail-open: a gate
// read error must not suppress the refresh.
func TestAWSResourceMaterializationGateErrorFailsOpen(t *testing.T) {
	t.Parallel()

	handler, _ := productiveAWSResourceGateHandler(&stubAffectedGraph{err: errors.New("graph down")})
	result, err := handler.Handle(context.Background(), awsResourceGateIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := result.SubSignals["refresh_affected_repos"]; got != 1 {
		t.Errorf("refresh_affected_repos = %v, want 1 (fail open)", got)
	}
}

func TestAWSResourceMaterializationHandleNoFactsIsNoOp(t *testing.T) {
	t.Parallel()

	writer := &recordingCloudResourceNodeWriter{}
	handler := AWSResourceMaterializationHandler{
		FactLoader: &stubFactLoader{},
		NodeWriter: writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.calls != 0 {
		t.Fatalf("writer.calls = %d, want 0 (no facts must not write)", writer.calls)
	}
}

func TestAWSResourceMaterializationHandlePublishesCanonicalNodesCommittedPhase(t *testing.T) {
	t.Parallel()

	publisher := &recordingGraphProjectionPhasePublisher{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-123",
		}),
	}}
	handler := AWSResourceMaterializationHandler{
		FactLoader:     loader,
		NodeWriter:     &recordingCloudResourceNodeWriter{},
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	if len(publisher.calls) != 1 {
		t.Fatalf("publisher.calls = %d, want 1 (Stage B gates on this readiness phase)", len(publisher.calls))
	}
	rows := publisher.calls[0]
	if len(rows) != 1 {
		t.Fatalf("published rows = %d, want 1", len(rows))
	}
	if got, want := rows[0].Key.Keyspace, gpphase.KeyspaceCloudResourceUID; got != want {
		t.Fatalf("keyspace = %q, want %q", got, want)
	}
	if got, want := rows[0].Phase, gpphase.PhaseCanonicalNodesCommitted; got != want {
		t.Fatalf("phase = %q, want %q", got, want)
	}
	if got, want := rows[0].Key.ScopeID, "scope-1"; got != want {
		t.Fatalf("scope = %q, want %q", got, want)
	}
	if got, want := rows[0].Key.GenerationID, "gen-1"; got != want {
		t.Fatalf("generation = %q, want %q", got, want)
	}
}

// TestAWSResourceMaterializationPublishesPhaseOnPoisonedGeneration proves the
// downstream-completion guarantee of per-fact isolation: a generation that
// contains a malformed aws_resource fact still publishes the
// CanonicalNodesCommitted readiness phase, so every downstream AWS edge domain
// that gates on it (relationship/EC2/S3/IAM materialization) is unblocked. Under
// the old batch-abort behavior the malformed fact would fail the handler, the
// phase would never publish, and every downstream domain would block forever on
// that generation. The valid fact in the batch still materializes its node.
func TestAWSResourceMaterializationPublishesPhaseOnPoisonedGeneration(t *testing.T) {
	t.Parallel()

	publisher := &recordingGraphProjectionPhasePublisher{}
	writer := &recordingCloudResourceNodeWriter{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		// Malformed: account_id absent → quarantined, produces no node.
		awsResourceEnvelope(map[string]any{
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-poison",
		}),
		// Valid: must still materialize.
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-good",
		}),
	}}
	handler := AWSResourceMaterializationHandler{
		FactLoader:     loader,
		NodeWriter:     writer,
		PhasePublisher: publisher,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-poison",
		ScopeID:      "scope-1",
		GenerationID: "gen-poison",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle returned error %v; a poisoned generation must still Ack so downstream is unblocked", err)
	}

	// The readiness phase MUST publish despite the quarantined fact.
	if len(publisher.calls) != 1 {
		t.Fatalf("publisher.calls = %d, want 1; the readiness phase must publish on a poisoned generation to unblock downstream", len(publisher.calls))
	}
	if got := publisher.calls[0][0].Phase; got != gpphase.PhaseCanonicalNodesCommitted {
		t.Fatalf("published phase = %q, want %q", got, gpphase.PhaseCanonicalNodesCommitted)
	}

	// The valid fact still materialized exactly one node; the malformed one did not.
	if writer.calls != 1 || len(writer.rows) != 1 {
		t.Fatalf("node writer calls=%d rows=%d, want 1 and 1 (only the valid fact materializes)", writer.calls, len(writer.rows))
	}

	// The quarantine is visible on the per-intent signal.
	if got := result.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
	}
}

func TestAWSResourceMaterializationHandlePublishesPhaseOnEmptyGeneration(t *testing.T) {
	t.Parallel()

	// A generation that scanned zero materializable resources must still
	// publish the canonical-nodes-committed phase, otherwise Stage B (the AWS
	// relationship edge projection) never observes that Stage A completed and
	// blocks forever on the readiness gate.
	publisher := &recordingGraphProjectionPhasePublisher{}
	writer := &recordingCloudResourceNodeWriter{}
	handler := AWSResourceMaterializationHandler{
		FactLoader:     &stubFactLoader{},
		NodeWriter:     writer,
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	if writer.calls != 0 {
		t.Fatalf("writer.calls = %d, want 0 (no facts must not write)", writer.calls)
	}
	if len(publisher.calls) != 1 {
		t.Fatalf("publisher.calls = %d, want 1 (empty generation must still unblock Stage B)", len(publisher.calls))
	}
	if got, want := publisher.calls[0][0].Phase, gpphase.PhaseCanonicalNodesCommitted; got != want {
		t.Fatalf("phase = %q, want %q", got, want)
	}
}

func TestAWSResourceMaterializationHandleDoesNotPublishPhaseOnWriteFailure(t *testing.T) {
	t.Parallel()

	// Publishing the readiness gate after a failed node write would let Stage B
	// resolve edges against nodes that never committed. The phase must only be
	// published once the canonical node write succeeds.
	publisher := &recordingGraphProjectionPhasePublisher{}
	writer := &recordingCloudResourceNodeWriter{err: errors.New("graph backend unavailable")}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_vpc",
			"resource_id":   "vpc-123",
		}),
	}}
	handler := AWSResourceMaterializationHandler{
		FactLoader:     loader,
		NodeWriter:     writer,
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       DomainAWSResourceMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err == nil {
		t.Fatal("expected error when node write fails")
	}

	if len(publisher.calls) != 0 {
		t.Fatalf("publisher.calls = %d, want 0 (no readiness gate after a failed write)", len(publisher.calls))
	}
}

// aliasOnlyIAMClient is an iam.Client that reports one account alias and no
// other IAM resources.
type aliasOnlyIAMClient struct{ aliases []string }

func (aliasOnlyIAMClient) ListRoles(context.Context) ([]iamscanner.Role, error) { return nil, nil }
func (aliasOnlyIAMClient) ListUsers(context.Context) ([]iamscanner.User, error) { return nil, nil }
func (aliasOnlyIAMClient) ListPolicies(context.Context) ([]iamscanner.Policy, error) {
	return nil, nil
}

func (aliasOnlyIAMClient) ListInstanceProfiles(context.Context) ([]iamscanner.InstanceProfile, error) {
	return nil, nil
}

func (aliasOnlyIAMClient) ListOIDCProviders(context.Context) ([]iamscanner.OIDCProvider, error) {
	return nil, nil
}

func (c aliasOnlyIAMClient) ListAccountAliases(context.Context) ([]string, error) {
	return c.aliases, nil
}

func (aliasOnlyIAMClient) ListCoverageWarnings(context.Context) ([]iamscanner.CoverageWarning, error) {
	return nil, nil
}

// TestIAMAccountAliasMaterializesAsAWSAccountNode proves the aws_account
// resource emitted by iam.Scanner for an IAM account alias reaches the
// CloudResource row shape that the security account-name hydration query reads
// (resource_type, resource_id/account_id, name, scope_id).
func TestIAMAccountAliasMaterializesAsAWSAccountNode(t *testing.T) {
	t.Parallel()

	boundary := awscloud.Boundary{
		AccountID:           "123456789012",
		Region:              "aws-global",
		ServiceKind:         awscatalog.ServiceIAM,
		ScopeID:             "aws:123456789012:aws-global",
		GenerationID:        "aws:123456789012:aws-global:iam:1",
		CollectorInstanceID: "aws-test",
		FencingToken:        1,
		ObservedAt:          time.Date(2026, 5, 13, 12, 0, 0, 0, time.UTC),
	}
	envelopes, err := (iamscanner.Scanner{Client: aliasOnlyIAMClient{aliases: []string{"acme-prod"}}}).Scan(
		context.Background(), boundary,
	)
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}

	rows, _, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1: %#v", len(rows), rows)
	}
	wantARN := "arn:aws:iam::123456789012:root"
	for key, want := range map[string]string{
		"resource_type": "aws_account",
		"resource_id":   wantARN,
		"arn":           wantARN,
		"account_id":    "123456789012",
		"name":          "acme-prod",
		"scope_id":      boundary.ScopeID,
	} {
		if got := anyToString(rows[0][key]); got != want {
			t.Fatalf("rows[0][%q] = %q, want %q", key, got, want)
		}
	}
}
