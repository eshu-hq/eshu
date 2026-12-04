// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcan

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func serviceSliceIntent(scopeID, generationID string, now time.Time) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:       "intent-" + scopeID + "-" + generationID,
		ScopeID:        scopeID,
		GenerationID:   generationID,
		Domain:         reducercontract.DomainIAMCanPerformMaterialization,
		EntityKeys:     []string{"aws_resource_materialization:" + scopeID},
		EnqueuedAt:     now,
		AvailableAt:    now,
		CycleStartedAt: now,
	}
}

// TestIAMCanPerformLocalTargetResolvesWithoutSelfDeferral proves Fix 3a (#12027):
// when IAM permissions and target resources share a scope (either a 3-part
// single-activation regional scope or a 4-part service slice such as :core),
// target ARNs already present in local resourceEnvelopes are excluded from
// CrossScopeTargets so the handler resolves them immediately with zero
// cross-scope lookup and zero iam_can_perform_target_not_ready self-deferral.
func TestIAMCanPerformLocalTargetResolvesWithoutSelfDeferral(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		scopeID string
	}{
		{name: "3-part regional scope", scopeID: "aws:123456789012:us-east-1"},
		{name: "4-part multi-service slice", scopeID: "aws:123456789012:us-east-1:core"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := waitTestNow()
			loader := &fakeCrossScopeTargets{snapshot: CrossScopeTargetSnapshot{}}
			writer := &recordingIAMCanPerformWriter{}
			handler := IAMCanPerformMaterializationHandler{
				FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
					crossScopeRoleFact(),
					crossScopeBucketFact(crossScopeBucket),
					crossScopePermission([]string{"s3:putobject"}, []string{crossScopeBucket}),
				}},
				Writer:            writer,
				CrossScopeTargets: loader,
				ReadinessWaits:    newMemoryWaitLedger(),
				Now:               func() time.Time { return now },
			}

			result, err := handler.Handle(context.Background(), serviceSliceIntent(tc.scopeID, "gen-1", now))
			if err != nil {
				t.Fatalf("Handle() error = %v, want nil (no self-deferral on local target)", err)
			}
			if len(loader.requests) != 0 {
				t.Fatalf("CrossScopeTargets calls = %d, want 0 for local target (requests=%+v)", len(loader.requests), loader.requests)
			}
			if len(writer.edgeRows) != 1 || result.CanonicalWrites != 1 {
				t.Fatalf("edges=%d writes=%d, want 1", len(writer.edgeRows), result.CanonicalWrites)
			}
			wantResource := cloudjoin.CloudResourceUID(crossScopeAccount, "us-east-1", iamCanPerformResourceTypeS3Bucket, crossScopeBucket)
			if got := writer.edgeRows[0]["resource_uid"]; got != wantResource {
				t.Fatalf("resource_uid = %v, want %v", got, wantResource)
			}
		})
	}
}

// TestIAMCanPerformMixedLocalAndSiblingSliceTargetsRequestsOnlyRemote proves
// that when one policy references both a local-slice resource and a sibling-slice
// resource, only the sibling-slice ARN is sent to CrossScopeTargets.
func TestIAMCanPerformMixedLocalAndSiblingSliceTargetsRequestsOnlyRemote(t *testing.T) {
	t.Parallel()

	now := waitTestNow()
	kmsARN := "arn:aws:kms:us-east-1:123456789012:key/slice-key-1"
	kmsFact := resourceEnvelope(crossScopeAccount, "us-east-1", iamCanPerformResourceTypeKMSKey, kmsARN, kmsARN)
	securitySlice := "aws:123456789012:us-east-1:security"

	loader := &fakeCrossScopeTargets{
		snapshot: CrossScopeTargetSnapshot{
			Scopes: []CrossScopeTargetScope{{
				ScopeID:            securitySlice,
				ActiveGenerationID: "sec-gen-1",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{securitySlice: {kmsFact}},
		},
	}
	writer := &recordingIAMCanPerformWriter{}
	handler := IAMCanPerformMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			crossScopeRoleFact(),
			crossScopeBucketFact(crossScopeBucket),
			crossScopePermission([]string{"s3:putobject"}, []string{crossScopeBucket}),
			crossScopePermission([]string{"kms:decrypt"}, []string{kmsARN}),
		}},
		Writer:            writer,
		CrossScopeTargets: loader,
		ReadinessWaits:    newMemoryWaitLedger(),
		Now:               func() time.Time { return now },
	}

	result, err := handler.Handle(context.Background(), serviceSliceIntent("aws:123456789012:us-east-1:core", "core-gen-1", now))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.requests) != 1 {
		t.Fatalf("loader calls = %d, want 1", len(loader.requests))
	}
	wantTargets := []CrossScopeTarget{{ServiceKind: "kms", Region: "us-east-1", ARN: kmsARN}}
	if got := loader.requests[0].Targets; !slices.Equal(got, wantTargets) {
		t.Fatalf("requested targets = %+v, want %+v (local bucket must be excluded)", got, wantTargets)
	}
	if len(writer.edgeRows) != 2 || result.CanonicalWrites != 2 {
		t.Fatalf("edges=%d writes=%d, want 2 (1 local + 1 cross-slice)", len(writer.edgeRows), result.CanonicalWrites)
	}
}

// TestIAMCanPerformCrossSliceAndRegionalReadinessWaits proves Fix 3b (#12027):
// 4-part service-slice slugs (such as :core -> :storage) and 3-part regional
// scopes (aws:<acct>:<region>) both resolve cross-scope CAN_PERFORM edges,
// respect readiness waits while the sibling slice is pending, and use the cheap
// poll path without assuming parts[3] == service_kind.
func TestIAMCanPerformCrossSliceAndRegionalReadinessWaits(t *testing.T) {
	t.Parallel()

	t.Run("4-part :core to :storage slice readiness wait and resolve", func(t *testing.T) {
		t.Parallel()
		clock := waitTestNow()
		ledger := newMemoryWaitLedger()
		coreScope := "aws:123456789012:us-east-1:core"
		storageScope := "aws:123456789012:us-east-1:storage"

		loader := &fakeCrossScopeTargets{
			snapshot: CrossScopeTargetSnapshot{
				Scopes: []CrossScopeTargetScope{{
					ScopeID:           storageScope,
					GenerationPending: true,
				}},
			},
		}
		factLoader := &stubFactLoader{envelopes: []facts.Envelope{
			crossScopeRoleFact(),
			crossScopePermission([]string{"s3:putobject"}, []string{crossScopeBucket}),
		}}
		writer := &recordingIAMCanPerformWriter{}
		handler := IAMCanPerformMaterializationHandler{
			FactLoader:        factLoader,
			Writer:            writer,
			CrossScopeTargets: loader,
			ReadinessWaits:    ledger,
			Now:               func() time.Time { return clock },
		}
		intent := serviceSliceIntent(coreScope, "core-gen-1", clock)

		_, err := handler.Handle(context.Background(), intent)
		requireTargetNotReady(t, err)

		clock = clock.Add(30 * time.Second)
		loadsBefore := factLoader.calls
		_, err = handler.Handle(context.Background(), intent)
		requireTargetNotReady(t, err)
		if factLoader.calls != loadsBefore {
			t.Fatalf("unchanged poll loaded facts (%d extra calls), want cheap poll path", factLoader.calls-loadsBefore)
		}

		clock = clock.Add(30 * time.Second)
		loader.snapshot = CrossScopeTargetSnapshot{
			Scopes: []CrossScopeTargetScope{{
				ScopeID:            storageScope,
				ActiveGenerationID: "storage-gen-1",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{storageScope: {crossScopeBucketFact(crossScopeBucket)}},
		}
		resolved := &recordingIAMCanPerformWriter{}
		handler.Writer = resolved
		if _, err := handler.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle() after :storage committed error = %v, want nil", err)
		}
		if len(resolved.edgeRows) != 1 {
			t.Fatalf("edge rows = %d, want 1", len(resolved.edgeRows))
		}
	})

	t.Run("3-part regional scope to 4-part sibling slice in another region with poll", func(t *testing.T) {
		t.Parallel()
		clock := waitTestNow()
		ledger := newMemoryWaitLedger()
		eastRegional := "aws:123456789012:us-east-1"
		westSecurity := "aws:123456789012:us-west-2:security"
		kmsARN := "arn:aws:kms:us-west-2:123456789012:key/west-key-1"
		kmsFact := resourceEnvelope(crossScopeAccount, "us-west-2", iamCanPerformResourceTypeKMSKey, kmsARN, kmsARN)

		loader := &fakeCrossScopeTargets{
			snapshot: CrossScopeTargetSnapshot{
				Scopes: []CrossScopeTargetScope{{
					ScopeID:           westSecurity,
					GenerationPending: true,
				}},
			},
		}
		factLoader := &stubFactLoader{envelopes: []facts.Envelope{
			crossScopeRoleFact(),
			crossScopePermission([]string{"kms:decrypt"}, []string{kmsARN}),
		}}
		handler := IAMCanPerformMaterializationHandler{
			FactLoader:        factLoader,
			Writer:            &recordingIAMCanPerformWriter{},
			CrossScopeTargets: loader,
			ReadinessWaits:    ledger,
			Now:               func() time.Time { return clock },
		}
		intent := serviceSliceIntent(eastRegional, "east-gen-1", clock)

		_, err := handler.Handle(context.Background(), intent)
		requireTargetNotReady(t, err)
		if len(loader.requests) != 1 || loader.requests[0].AccountID != crossScopeAccount || loader.requests[0].ExcludeScopeID != eastRegional {
			t.Fatalf("request = %+v, want account %s excluding %s", loader.requests, crossScopeAccount, eastRegional)
		}

		clock = clock.Add(30 * time.Second)
		loadsBefore := factLoader.calls
		_, err = handler.Handle(context.Background(), intent)
		requireTargetNotReady(t, err)
		if factLoader.calls != loadsBefore {
			t.Fatalf("3-part unchanged poll loaded facts (%d extra calls), want cheap poll path", factLoader.calls-loadsBefore)
		}

		clock = clock.Add(30 * time.Second)
		loader.snapshot = CrossScopeTargetSnapshot{
			Scopes: []CrossScopeTargetScope{{
				ScopeID:            westSecurity,
				ActiveGenerationID: "west-sec-gen-1",
				GenerationActive:   true,
				NodesCommitted:     true,
			}},
			Resources: map[string][]facts.Envelope{westSecurity: {kmsFact}},
		}
		resolved := &recordingIAMCanPerformWriter{}
		handler.Writer = resolved
		if _, err := handler.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle() after westSecurity committed error = %v, want nil", err)
		}
		if len(resolved.edgeRows) != 1 {
			t.Fatalf("edge rows = %d, want 1", len(resolved.edgeRows))
		}
	})
}

// TestScopeCouldHoldTargetSupportsThreeAndFourPartSlices verifies positive and
// negative matching of 3-part and 4-part AWS scopes without service-slug coupling.
func TestScopeCouldHoldTargetSupportsThreeAndFourPartSlices(t *testing.T) {
	t.Parallel()

	kmsWest := CrossScopeTarget{ServiceKind: "kms", Region: "us-west-2", ARN: "arn:aws:kms:us-west-2:123456789012:key/abc"}
	s3Any := CrossScopeTarget{ServiceKind: "s3", Region: "", ARN: crossScopeBucket}

	cases := []struct {
		name    string
		scopeID string
		target  CrossScopeTarget
		want    bool
	}{
		{name: "3-part same region", scopeID: "aws:123456789012:us-west-2", target: kmsWest, want: true},
		{name: "4-part slice slug same region", scopeID: "aws:123456789012:us-west-2:security", target: kmsWest, want: true},
		{name: "4-part service slug same region", scopeID: "aws:123456789012:us-west-2:kms", target: kmsWest, want: true},
		{name: "3-part other region rejected", scopeID: "aws:123456789012:us-east-1", target: kmsWest, want: false},
		{name: "4-part other region rejected", scopeID: "aws:123456789012:us-east-1:security", target: kmsWest, want: false},
		{name: "3-part any region for s3", scopeID: "aws:123456789012:eu-west-1", target: s3Any, want: true},
		{name: "4-part slice any region for s3", scopeID: "aws:123456789012:eu-west-1:storage", target: s3Any, want: true},
		{name: "2-part malformed rejected", scopeID: "aws:123456789012", target: s3Any, want: false},
		{name: "5-part malformed rejected", scopeID: "aws:123456789012:us-west-2:core:extra", target: kmsWest, want: false},
		{name: "trailing colon rejected", scopeID: "aws:123456789012:us-west-2:", target: kmsWest, want: false},
		{name: "non-aws scope rejected", scopeID: "gcp:proj:us-west-2", target: kmsWest, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := scopeCouldHoldTarget(tc.scopeID, tc.target); got != tc.want {
				t.Fatalf("scopeCouldHoldTarget(%q, %+v) = %v, want %v", tc.scopeID, tc.target, got, tc.want)
			}
		})
	}
}
