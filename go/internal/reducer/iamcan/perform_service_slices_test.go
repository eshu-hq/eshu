// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcan

import (
	"context"
	"fmt"
	"io"
	"log/slog"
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

// TestIAMCanPerformActiveSiblingExistsTargetAbsentSettlesUnresolved proves
// that when an active committed sibling AWS scope exists in the target region
// (for example aws:111122223333:us-east-1:core) and the requested target ARNs
// (regional KMS key and regionless S3 bucket) are absent from all active
// sibling scopes, iamcan settles cleanly as unresolved with zero retryable
// IAMCanPerformTargetNotReadyError defer and zero readiness-wait ledger rows.
func TestIAMCanPerformActiveSiblingExistsTargetAbsentSettlesUnresolved(t *testing.T) {
	t.Parallel()

	now := waitTestNow()
	const (
		accountID = "111122223333"
		iamScope  = "aws:111122223333:us-east-1:iam"
		coreSlice = "aws:111122223333:us-east-1:core"
		roleARN   = "arn:aws:iam::111122223333:role/app-role"
		absentKMS = "arn:aws:kms:us-east-1:111122223333:key/missing-key-1"
		absentS3  = "arn:aws:s3:::missing-bucket-1"
	)

	roleFact := resourceEnvelope(accountID, "us-east-1", "aws_iam_role", roleARN, roleARN)
	kmsPerm := escalationPermissionEnvelope(roleARN, "Allow", []string{"kms:decrypt"}, []string{absentKMS})
	kmsPerm.Payload["account_id"] = accountID
	kmsPerm.Payload["region"] = "us-east-1"
	kmsPerm.Payload["principal_type"] = "role"
	s3Perm := escalationPermissionEnvelope(roleARN, "Allow", []string{"s3:getobject"}, []string{absentS3})
	s3Perm.Payload["account_id"] = accountID
	s3Perm.Payload["region"] = "us-east-1"
	s3Perm.Payload["principal_type"] = "role"

	snapshot := CrossScopeTargetSnapshot{
		Scopes: []CrossScopeTargetScope{{
			ScopeID:            coreSlice,
			ActiveGenerationID: "core-gen-1",
			GenerationActive:   true,
			NodesCommitted:     true,
		}},
		Resources: map[string][]facts.Envelope{},
	}

	// Verify classification directly: both targets settle as unresolved, not missing.
	decided := decideCrossScopeTargets([]CrossScopeTarget{
		{ServiceKind: "kms", Region: "us-east-1", ARN: absentKMS},
		{ServiceKind: "s3", Region: "", ARN: absentS3},
	}, snapshot)
	if len(decided.missing) != 0 {
		t.Fatalf("missing = %v, want empty (active sibling exists; absent targets must settle unresolved)", decided.missing)
	}
	if got := decided.outcomes[crossScopeTargetUnresolved]; got != 2 {
		t.Fatalf("unresolved outcomes = %d, want 2 (outcomes=%+v)", got, decided.outcomes)
	}
	if got := decided.outcomes[crossScopeTargetNotReady]; got != 0 {
		t.Fatalf("not_ready outcomes = %d, want 0", got)
	}
	if got := decided.outcomes[crossScopeTargetScopeUnregistered]; got != 0 {
		t.Fatalf("scope_unregistered outcomes = %d, want 0", got)
	}

	// Verify end-to-end handler execution settles cleanly without deferring.
	ledger := newMemoryWaitLedger()
	loader := &fakeCrossScopeTargets{snapshot: snapshot}
	writer := &recordingIAMCanPerformWriter{}
	handler := IAMCanPerformMaterializationHandler{
		FactLoader:        &stubFactLoader{envelopes: []facts.Envelope{roleFact, kmsPerm, s3Perm}},
		Writer:            writer,
		CrossScopeTargets: loader,
		ReadinessWaits:    ledger,
		Now:               func() time.Time { return now },
	}

	result, err := handler.Handle(context.Background(), serviceSliceIntent(iamScope, "iam-gen-1", now))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil (settled unresolved without retryable defer)", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	if len(writer.edgeRows) != 0 || result.CanonicalWrites != 0 {
		t.Fatalf("edges=%d writes=%d, want 0", len(writer.edgeRows), result.CanonicalWrites)
	}
	if len(loader.requests) != 1 {
		t.Fatalf("CrossScopeTargets calls = %d, want 1", len(loader.requests))
	}
	if len(ledger.rows) != 0 {
		t.Fatalf("readiness wait rows = %+v, want none when settled unresolved", ledger.rows)
	}
}

func syntheticSliceResourceEnvelopes(n int) []facts.Envelope {
	envelopes := make([]facts.Envelope, 0, n+1)
	envelopes = append(envelopes, crossScopeRoleFact())
	for i := 0; i < n; i++ {
		arn := fmt.Sprintf("arn:aws:s3:::bench-slice-bucket-%05d", i)
		envelopes = append(envelopes, resourceEnvelope(crossScopeAccount, "us-east-1", iamCanPerformResourceTypeS3Bucket, arn, arn))
	}
	return envelopes
}

// BenchmarkIAMCanPerformLocalResourceExclusion measures Handle cost over
// 10,000 local aws_resource envelopes both when a non-IAM slice carries zero
// permissions (must skip local-ARN/join-index decode completely) and when a
// shared slice carries 50 permissions targeting local resources (must build
// the join index once, never a duplicate O(N) decode pass).
func BenchmarkIAMCanPerformLocalResourceExclusion(b *testing.B) {
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(prevLogger) })

	const resourceCount = 10_000
	baseResources := syntheticSliceResourceEnvelopes(resourceCount)
	now := waitTestNow()

	b.Run("zero_permissions_10k_resources", func(b *testing.B) {
		handler := IAMCanPerformMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: baseResources},
			Writer:            &recordingIAMCanPerformWriter{},
			CrossScopeTargets: &fakeCrossScopeTargets{},
			Now:               func() time.Time { return now },
		}
		intent := serviceSliceIntent("aws:123456789012:us-east-1:ecr", "ecr-gen-1", now)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := handler.Handle(context.Background(), intent); err != nil {
				b.Fatalf("Handle() error = %v", err)
			}
		}
	})

	b.Run("50_permissions_10k_local_resources", func(b *testing.B) {
		envelopes := make([]facts.Envelope, 0, len(baseResources)+50)
		envelopes = append(envelopes, baseResources...)
		for i := 0; i < 50; i++ {
			arn := fmt.Sprintf("arn:aws:s3:::bench-slice-bucket-%05d", i*200)
			envelopes = append(envelopes, crossScopePermission([]string{"s3:getobject"}, []string{arn}))
		}
		loader := &fakeCrossScopeTargets{}
		handler := IAMCanPerformMaterializationHandler{
			FactLoader:        &stubFactLoader{envelopes: envelopes},
			Writer:            &recordingIAMCanPerformWriter{},
			CrossScopeTargets: loader,
			Now:               func() time.Time { return now },
		}
		intent := serviceSliceIntent("aws:123456789012:us-east-1:core", "core-gen-1", now)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := handler.Handle(context.Background(), intent); err != nil {
				b.Fatalf("Handle() error = %v", err)
			}
		}
		if len(loader.requests) != 0 {
			b.Fatalf("CrossScopeTargets calls = %d, want 0 for local targets", len(loader.requests))
		}
	})
}
