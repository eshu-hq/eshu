// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type recordingContainerImageIdentityHeldSupportLoader struct {
	calls     int
	imageRefs []string
	supports  []ContainerImageIdentityPriorSupport
}

func (loader *recordingContainerImageIdentityHeldSupportLoader) LoadHeldContainerImageIdentitySupports(
	_ context.Context,
	_ string,
	_ string,
	_ int64,
	imageRefs []string,
) ([]ContainerImageIdentityPriorSupport, error) {
	loader.calls++
	loader.imageRefs = append([]string(nil), imageRefs...)
	return append([]ContainerImageIdentityPriorSupport(nil), loader.supports...), nil
}

type recordingContainerImageIdentitySupportDB struct {
	prepareQuery        string
	execQuery           string
	claimValid          bool
	legacyDeleted       int
	supportChanged      bool
	prevHadSemanticHash bool
	prevSupportsJSON    []byte
	supportJSON         string
	semanticHash        []byte
	activationEpoch     int64
}

func (db *recordingContainerImageIdentitySupportDB) ExecContainerImageIdentitySupportPublish(
	_ context.Context,
	prepareQuery string,
	_ []any,
	query string,
	args ...any,
) (ContainerImageIdentitySupportPublishResult, error) {
	db.prepareQuery = prepareQuery
	db.execQuery = query
	if len(args) >= 17 {
		db.supportJSON, _ = args[16].(string)
	}
	if len(args) >= 18 {
		db.semanticHash, _ = args[17].([]byte)
	}
	return ContainerImageIdentitySupportPublishResult{
		LegacyRowsDeleted:   db.legacyDeleted,
		ClaimValid:          db.claimValid,
		SupportChanged:      db.supportChanged,
		PrevHadSemanticHash: db.prevHadSemanticHash,
		PrevSupportsJSON:    db.prevSupportsJSON,
	}, nil
}

func (db *recordingContainerImageIdentitySupportDB) ContainerImageIdentityActivationEpoch(
	context.Context,
	string,
	string,
) (int64, error) {
	return db.activationEpoch, nil
}

func TestContainerImageIdentitySemanticHashIgnoresLineageFields(t *testing.T) {
	t.Parallel()

	baseWrite := ContainerImageIdentityWrite{
		ScopeID: "repository:github.com/org/app",
		Decisions: []ContainerImageIdentityDecision{{
			Digest:              "sha256:aaa",
			ImageRef:            "ghcr.io/org/app:v1",
			RepositoryID:        "github.com/org/app",
			SourceRepositoryIDs: []string{"github.com/org/app"},
			Outcome:             reducercontract.ContainerImageIdentityExactDigest,
			IdentityStrength:    "exact_digest",
			SourceRevision:      "abc123",
			CanonicalWrites:     1,
			EvidenceFactIDs:     []string{"fact-gen-1"},
		}},
	}
	replayedWrite := baseWrite
	replayedWrite.Decisions = []ContainerImageIdentityDecision{baseWrite.Decisions[0]}
	replayedWrite.Decisions[0].EvidenceFactIDs = []string{"fact-gen-2", "fact-gen-3"}

	setA, err := buildContainerImageIdentitySupportSet(baseWrite, nil)
	if err != nil {
		t.Fatalf("build setA: %v", err)
	}
	setB, err := buildContainerImageIdentitySupportSet(replayedWrite, nil)
	if err != nil {
		t.Fatalf("build setB: %v", err)
	}
	if bytes.Equal(setA.ContentHash, setB.ContentHash) {
		t.Fatal("expected ContentHash to change when EvidenceFactIDs change")
	}
	if !bytes.Equal(setA.SemanticHash, setB.SemanticHash) {
		t.Fatal("expected SemanticHash to remain invariant when only EvidenceFactIDs change")
	}

	changedWrite := baseWrite
	changedWrite.Decisions = []ContainerImageIdentityDecision{baseWrite.Decisions[0]}
	changedWrite.Decisions[0].SourceRevision = "def456"
	setC, err := buildContainerImageIdentitySupportSet(changedWrite, nil)
	if err != nil {
		t.Fatalf("build setC: %v", err)
	}
	if bytes.Equal(setA.SemanticHash, setC.SemanticHash) {
		t.Fatal("expected SemanticHash to change when SourceRevision changes")
	}
}

func TestContainerImageIdentitySemanticChangedKeysSymmetricDiffAndCap(t *testing.T) {
	t.Parallel()

	prev := []containerImageIdentitySemanticSupport{
		{Digest: "sha256:kept", ImageRef: "ghcr.io/org/kept:1", RepositoryID: "github.com/org/kept", Outcome: "exact_digest"},
		{Digest: "sha256:removed", ImageRef: "ghcr.io/org/removed:1", RepositoryID: "github.com/org/removed", Outcome: "exact_digest"},
		{Digest: "sha256:modified", ImageRef: "ghcr.io/org/mod:1", RepositoryID: "github.com/org/mod-old", Outcome: "tag_resolved"},
	}
	next := []containerImageIdentitySemanticSupport{
		{Digest: "sha256:kept", ImageRef: "ghcr.io/org/kept:1", RepositoryID: "github.com/org/kept", Outcome: "exact_digest"},
		{Digest: "sha256:added", ImageRef: "GHCR.io/org/added:2", RepositoryID: "github.com/org/added", Outcome: "exact_digest"},
		{Digest: "sha256:modified", ImageRef: "ghcr.io/org/mod:1", RepositoryID: "github.com/org/mod-new", Outcome: "exact_digest"},
	}
	diff := containerImageIdentitySemanticChangedKeys("oci-registry://ghcr.io/org", prev, next)
	if diff.Unbounded {
		t.Fatalf("unexpected unbounded diff: %+v", diff)
	}
	wantDigests := []string{"sha256:added", "sha256:modified", "sha256:removed"}
	if !reflect.DeepEqual(diff.Digests, wantDigests) {
		t.Fatalf("diff.Digests = %v, want %v", diff.Digests, wantDigests)
	}
	wantRefs := []string{"ghcr.io/org/added:2", "ghcr.io/org/mod:1", "ghcr.io/org/removed:1"}
	if !reflect.DeepEqual(diff.ImageRefs, wantRefs) {
		t.Fatalf("diff.ImageRefs = %v, want %v", diff.ImageRefs, wantRefs)
	}
	wantRepos := []string{"github.com/org/added", "github.com/org/mod-new", "github.com/org/mod-old", "github.com/org/removed"}
	if !reflect.DeepEqual(diff.RepositoryIDs, wantRepos) {
		t.Fatalf("diff.RepositoryIDs = %v, want %v", diff.RepositoryIDs, wantRepos)
	}

	// Over-cap diff fails open to unbounded with empty arrays.
	bigNext := make([]containerImageIdentitySemanticSupport, reducercontract.MaxCrossScopeTargetingKeys+1)
	for i := range bigNext {
		bigNext[i] = containerImageIdentitySemanticSupport{
			Digest: fmt.Sprintf("sha256:%064d", i),
		}
	}
	overCap := containerImageIdentitySemanticChangedKeys("oci-scope", nil, bigNext)
	if !overCap.Unbounded || len(overCap.Digests) != 0 {
		t.Fatalf("over-cap diff = %+v, want unbounded empty", overCap)
	}
}

func TestSupportWriterPropagatesFirstPublishBoundedAndDiff(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	baseWrite := ContainerImageIdentityWrite{
		IntentID:        "intent-1",
		ClaimEpoch:      1,
		ActivationEpoch: 1,
		ScopeID:         "oci-scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "oci",
		Cause:           "test",
		EvidenceAsOf:    now,
		Decisions: []ContainerImageIdentityDecision{{
			Digest:          "sha256:new",
			ImageRef:        "ghcr.io/org/app:v2",
			RepositoryID:    "github.com/org/app",
			Outcome:         reducercontract.ContainerImageIdentityExactDigest,
			CanonicalWrites: 1,
		}},
	}

	// First publish (PrevHadSemanticHash=false, empty prior) emits exact bounded keys (#11987).
	dbFirst := &recordingContainerImageIdentitySupportDB{
		claimValid:          true,
		supportChanged:      true,
		prevHadSemanticHash: false,
		prevSupportsJSON:    []byte("[]"),
	}
	writer := PostgresContainerImageIdentitySupportWriter{ClaimedExecer: dbFirst, Now: func() time.Time { return now }}
	resFirst, err := writer.WriteContainerImageIdentityDecisions(context.Background(), baseWrite)
	if err != nil {
		t.Fatalf("first publish: %v", err)
	}
	if !resFirst.SupportChanged || resFirst.ChangedKeysUnbounded {
		t.Fatalf("first publish result = %+v, want SupportChanged=true ChangedKeysUnbounded=false", resFirst)
	}
	if !reflect.DeepEqual(resFirst.ChangedDigests, []string{"sha256:new"}) ||
		!reflect.DeepEqual(resFirst.ChangedImageRefs, []string{"ghcr.io/org/app:v2"}) ||
		!reflect.DeepEqual(resFirst.ChangedRepositoryIDs, []string{"github.com/org/app"}) {
		t.Fatalf("first publish bounded keys mismatch: %+v", resFirst)
	}
	if len(dbFirst.semanticHash) != 32 {
		t.Fatalf("semanticHash len = %d, want 32", len(dbFirst.semanticHash))
	}

	// Subsequent publish with prior supports computes exact symmetric diff.
	prevJSON, err := json.Marshal([]containerImageIdentitySemanticSupport{{
		Digest:       "sha256:old",
		ImageRef:     "ghcr.io/org/app:v1",
		RepositoryID: "github.com/org/old",
		Outcome:      "exact_digest",
	}})
	if err != nil {
		t.Fatal(err)
	}
	dbNext := &recordingContainerImageIdentitySupportDB{
		claimValid:          true,
		supportChanged:      true,
		prevHadSemanticHash: true,
		prevSupportsJSON:    prevJSON,
	}
	writer.ClaimedExecer = dbNext
	resNext, err := writer.WriteContainerImageIdentityDecisions(context.Background(), baseWrite)
	if err != nil {
		t.Fatalf("second publish: %v", err)
	}
	if !resNext.SupportChanged || resNext.ChangedKeysUnbounded {
		t.Fatalf("second publish result = %+v, want bounded SupportChanged=true", resNext)
	}
	if !reflect.DeepEqual(resNext.ChangedDigests, []string{"sha256:new", "sha256:old"}) {
		t.Fatalf("ChangedDigests = %v, want [sha256:new sha256:old]", resNext.ChangedDigests)
	}
}

func TestRecordContainerImageIdentityCompletionSuppressedCounter(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	recordContainerImageIdentityCompletionSuppressed(context.Background(), inst, true)
	recordContainerImageIdentityCompletionSuppressed(context.Background(), inst, false)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var got int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_cross_scope_completion_suppressed_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				got += dp.Value
			}
		}
	}
	if got != 1 {
		t.Fatalf("eshu_dp_cross_scope_completion_suppressed_total = %d, want 1", got)
	}
}

func TestShouldEmitIdentityCompletionSuppressesSuperseded(t *testing.T) {
	t.Parallel()

	if ShouldEmitIdentityCompletion(reducercontract.Result{Status: reducercontract.ResultStatusSuperseded}) {
		t.Fatal("superseded result without SubSignals must not emit identity completion")
	}
	if ShouldEmitIdentityCompletion(reducercontract.Result{
		Status:     reducercontract.ResultStatusSuperseded,
		SubSignals: map[string]float64{SupportChangedSignal: 1},
	}) {
		t.Fatal("superseded result must not emit identity completion even with positive sub-signal")
	}
}

func TestApplySupportPublishChangedKeysWithoutPrevSemanticHash(t *testing.T) {
	t.Parallel()

	supportA := containerImageIdentitySemanticSupport{
		Digest:       "sha256:aaa",
		ImageRef:     "ghcr.io/org/app:v1",
		RepositoryID: "github.com/org/app",
		Outcome:      "exact_digest",
	}
	supportB := containerImageIdentitySemanticSupport{
		Digest:       "sha256:bbb",
		ImageRef:     "ghcr.io/org/app:v2",
		RepositoryID: "github.com/org/app-v2",
		Outcome:      "exact_digest",
	}
	prevAJSON, err := json.Marshal([]containerImageIdentitySemanticSupport{supportA})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("empty prior and empty next suppresses wake", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(0, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    []byte("[]"),
		}, nil)
		if res.SupportChanged || res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=false ChangedKeysUnbounded=false", res)
		}
		if len(res.ChangedDigests) != 0 || len(res.ChangedImageRefs) != 0 || len(res.ChangedRepositoryIDs) != 0 {
			t.Fatalf("expected empty changed keys, got %+v", res)
		}
	})

	t.Run("empty prior and non-empty next emits exact bounded keys", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    []byte("[]"),
		}, []containerImageIdentitySemanticSupport{supportA})
		if !res.SupportChanged || res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=false", res)
		}
		if !reflect.DeepEqual(res.ChangedDigests, []string{"sha256:aaa"}) ||
			!reflect.DeepEqual(res.ChangedImageRefs, []string{"ghcr.io/org/app:v1"}) ||
			!reflect.DeepEqual(res.ChangedRepositoryIDs, []string{"github.com/org/app"}) {
			t.Fatalf("unexpected bounded keys: %+v", res)
		}
	})

	t.Run("pre-migration identical supports suppresses wake", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    prevAJSON,
		}, []containerImageIdentitySemanticSupport{supportA})
		if res.SupportChanged || res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=false ChangedKeysUnbounded=false", res)
		}
	})

	t.Run("pre-migration changed supports emits symmetric diff", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    prevAJSON,
		}, []containerImageIdentitySemanticSupport{supportB})
		if !res.SupportChanged || res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=false", res)
		}
		if !reflect.DeepEqual(res.ChangedDigests, []string{"sha256:aaa", "sha256:bbb"}) {
			t.Fatalf("ChangedDigests = %v, want [sha256:aaa sha256:bbb]", res.ChangedDigests)
		}
	})

	t.Run("corrupt prior json fails open to unbounded", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    []byte("{not-json"),
		}, []containerImageIdentitySemanticSupport{supportA})
		if !res.SupportChanged || !res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=true", res)
		}
	})

	t.Run("legacy cutover with empty next fails open to unbounded", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(0, 0, 2, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			LegacyRowsDeleted:   2,
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    []byte("[]"),
		}, nil)
		if !res.SupportChanged || !res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=true", res)
		}
	})

	t.Run("legacy cutover with non-empty next fails open to unbounded", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 1, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			LegacyRowsDeleted:   1,
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    []byte("[]"),
		}, []containerImageIdentitySemanticSupport{supportA})
		if !res.SupportChanged || !res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=true", res)
		}
	})

	t.Run("nil prior json with empty next fails open to unbounded", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(0, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    nil,
		}, nil)
		if !res.SupportChanged || !res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=true", res)
		}
	})

	t.Run("nil prior json with non-empty next fails open to unbounded", func(t *testing.T) {
		t.Parallel()
		res := containerImageIdentityWriteResult(1, 0, 0, true)
		applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
			ClaimValid:          true,
			SupportChanged:      true,
			PrevHadSemanticHash: false,
			PrevSupportsJSON:    nil,
		}, []containerImageIdentitySemanticSupport{supportA})
		if !res.SupportChanged || !res.ChangedKeysUnbounded {
			t.Fatalf("result = %+v, want SupportChanged=true ChangedKeysUnbounded=true", res)
		}
	})
}

func TestApplySupportPublishChangedKeysWithPrevSemanticHashIdenticalSuppressesWake(t *testing.T) {
	t.Parallel()

	supportA := containerImageIdentitySemanticSupport{
		Digest:       "sha256:aaa",
		ImageRef:     "ghcr.io/org/app:v1",
		RepositoryID: "github.com/org/app",
		Outcome:      "exact_digest",
	}
	prevAJSON, err := json.Marshal([]containerImageIdentitySemanticSupport{supportA})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		prevJSON []byte
		next     []containerImageIdentitySemanticSupport
	}{
		{name: "identical_non_empty_with_prev_semantic_hash", prevJSON: prevAJSON, next: []containerImageIdentitySemanticSupport{supportA}},
		{name: "identical_empty_with_prev_semantic_hash", prevJSON: []byte("[]"), next: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := containerImageIdentityWriteResult(len(tc.next), 0, 0, true)
			applySupportPublishChangedKeys(&res, "oci-scope", ContainerImageIdentitySupportPublishResult{
				ClaimValid:          true,
				SupportChanged:      true,
				PrevHadSemanticHash: true,
				PrevSupportsJSON:    tc.prevJSON,
			}, tc.next)
			if res.SupportChanged || res.ChangedKeysUnbounded {
				t.Fatalf("result = %+v, want SupportChanged=false ChangedKeysUnbounded=false (#12876)", res)
			}
			if len(res.ChangedDigests) != 0 || len(res.ChangedImageRefs) != 0 || len(res.ChangedRepositoryIDs) != 0 {
				t.Fatalf("expected empty changed keys, got %+v", res)
			}
			if got := containerImageIdentityChangedKeysFromWrite(res); got != nil {
				t.Fatalf("changedKeys = %+v, want nil", got)
			}
		})
	}
}
