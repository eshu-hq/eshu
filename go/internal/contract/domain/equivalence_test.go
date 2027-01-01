// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestMovedIntentVocabulary pins the exact reducer intent vocabulary moved
// from go/internal/reducer/contract to this Layer 0 package.
func TestMovedIntentVocabulary(t *testing.T) {
	t.Parallel()

	if IntentStatusPending != "pending" {
		t.Fatalf("IntentStatusPending = %q, want %q", IntentStatusPending, "pending")
	}
	if IntentStatusClaimed != "claimed" {
		t.Fatalf("IntentStatusClaimed = %q, want %q", IntentStatusClaimed, "claimed")
	}
	if IntentStatusRunning != "running" {
		t.Fatalf("IntentStatusRunning = %q, want %q", IntentStatusRunning, "running")
	}
	if IntentStatusSucceeded != "succeeded" {
		t.Fatalf("IntentStatusSucceeded = %q, want %q", IntentStatusSucceeded, "succeeded")
	}
	if IntentStatusFailed != "failed" {
		t.Fatalf("IntentStatusFailed = %q, want %q", IntentStatusFailed, "failed")
	}
	if ResultStatusSucceeded != "succeeded" {
		t.Fatalf("ResultStatusSucceeded = %q, want %q", ResultStatusSucceeded, "succeeded")
	}
	if ResultStatusFailed != "failed" {
		t.Fatalf("ResultStatusFailed = %q, want %q", ResultStatusFailed, "failed")
	}
	if ResultStatusSuperseded != "superseded" {
		t.Fatalf("ResultStatusSuperseded = %q, want %q", ResultStatusSuperseded, "superseded")
	}
	if SharedEdgeTargetNotReadyFailureClass != "shared_edge_target_not_ready" {
		t.Fatalf("SharedEdgeTargetNotReadyFailureClass = %q, want shared_edge_target_not_ready", SharedEdgeTargetNotReadyFailureClass)
	}
	if !errors.Is(errors.Join(errors.New("wrap"), ErrExecutionClaimRejected), ErrExecutionClaimRejected) {
		t.Fatal("ErrExecutionClaimRejected must match through errors.Join")
	}
	if !IntentStatusSucceeded.Terminal() || !IntentStatusFailed.Terminal() {
		t.Fatal("succeeded and failed must be terminal")
	}
	if IntentStatusClaimed.Terminal() || IntentStatusPending.Terminal() || IntentStatusRunning.Terminal() {
		t.Fatal("pending, claimed, and running must not be terminal")
	}
	if err := IntentStatusClaimed.Validate(); err != nil {
		t.Fatalf("Validate(claimed) = %v, want nil", err)
	}
	if err := IntentStatus("bogus").Validate(); err == nil {
		t.Fatal("Validate(bogus) = nil, want error")
	}
	intent := Intent{ScopeID: "scope-a", GenerationID: "gen-1"}
	if got := intent.ScopeGenerationKey(); got != "scope-a:gen-1" {
		t.Fatalf("ScopeGenerationKey = %q, want scope-a:gen-1", got)
	}
	failure := &FailureRecord{FailureClass: "timeout", Message: "m", Details: "d"}
	cloned := Intent{EntityKeys: []string{"a"}, Failure: failure}.Clone()
	if len(cloned.EntityKeys) != 1 || cloned.Failure == failure {
		t.Fatal("Clone must detach slices and the failure record")
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	withStatus := intent.WithStatus(IntentStatusClaimed, at)
	if withStatus.Status != IntentStatusClaimed || withStatus.ClaimedAt == nil || !withStatus.ClaimedAt.Equal(at) {
		t.Fatal("WithStatus(claimed) must stamp ClaimedAt")
	}
	succeeded := intent.WithStatus(IntentStatusSucceeded, at)
	if succeeded.CompletedAt == nil || !succeeded.CompletedAt.Equal(at) {
		t.Fatal("WithStatus(succeeded) must stamp CompletedAt")
	}
}

// TestMovedResultVocabulary pins the Result shape moved from
// go/internal/reducer/contract.
func TestMovedResultVocabulary(t *testing.T) {
	t.Parallel()

	result := Result{
		IntentID: "intent-1",
		Domain:   DomainWorkloadMaterialization,
		Status:   ResultStatusSuperseded,
		SubSignals: map[string]float64{
			"input_ready": 1.0,
		},
		CrossScopeChangedKeys: &CrossScopeChangedKeys{Digests: []string{"abc"}},
		CompletedAt:           time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if result.Domain != "workload_materialization" {
		t.Fatalf("Result.Domain = %q, want workload_materialization", result.Domain)
	}
	if result.SubSignals["input_ready"] != 1.0 {
		t.Fatalf("Result.SubSignals[input_ready] = %v, want 1.0", result.SubSignals["input_ready"])
	}
	if len(result.CrossScopeChangedKeys.Digests) != 1 {
		t.Fatal("Result must carry its cross-scope changed keys")
	}
}

// TestMovedGenerationVocabulary pins the generation gate vocabulary moved
// from go/internal/reducer/contract.
func TestMovedGenerationVocabulary(t *testing.T) {
	t.Parallel()

	if GenerationActivationNotReadyFailureClass != "generation_activation_not_ready" {
		t.Fatalf("GenerationActivationNotReadyFailureClass = %q, want generation_activation_not_ready", GenerationActivationNotReadyFailureClass)
	}
	if !errors.Is(GenerationNotYetActiveError{}, ErrGenerationNotYetActive) {
		t.Fatal("GenerationNotYetActiveError must unwrap to ErrGenerationNotYetActive")
	}
	pending := GenerationNotYetActiveError{ScopeID: "s", GenerationID: "g", ActiveGenerationID: "a"}
	if !pending.Retryable() {
		t.Fatal("GenerationNotYetActiveError must be retryable")
	}
	if pending.FailureClass() != GenerationActivationNotReadyFailureClass {
		t.Fatalf("FailureClass = %q, want the activation-not-ready class", pending.FailureClass())
	}
	if msg := pending.Error(); !strings.Contains(msg, "scope s") || !strings.Contains(msg, "generation g pending") {
		t.Fatalf("Error() = %q, want scope and generation", msg)
	}
	lookup := GenerationRebindLookupError{ScopeID: "s", GenerationID: "g", Err: errors.New("boom")}
	if !lookup.Retryable() {
		t.Fatal("GenerationRebindLookupError must be retryable")
	}
	if !errors.Is(lookup.Unwrap(), lookup.Err) {
		t.Fatal("GenerationRebindLookupError must unwrap to the lookup failure")
	}
	exhausted := GenerationRebindExhaustedError{ScopeID: "s", GenerationID: "g", ActiveGenerationID: "a", Rebounds: 3}
	if !exhausted.Retryable() {
		t.Fatal("GenerationRebindExhaustedError must be retryable")
	}
	if msg := exhausted.Error(); !strings.Contains(msg, "3 rebound(s)") {
		t.Fatalf("Error() = %q, want the rebound count", msg)
	}
	candidate := EC2PostureCandidate{UID: "uid-1", AccountID: "123", Region: "us-east-1", InstanceID: "i-1"}
	if candidate.UID != "uid-1" || candidate.InstanceID != "i-1" {
		t.Fatal("EC2PostureCandidate must carry the probe tuple")
	}
}

// TestMovedCrossScopeVocabulary pins the cross-scope targeting vocabulary
// moved from go/internal/reducer/contract.
func TestMovedCrossScopeVocabulary(t *testing.T) {
	t.Parallel()

	if MaxCrossScopeTargetingKeys != 1024 {
		t.Fatalf("MaxCrossScopeTargetingKeys = %d, want 1024", MaxCrossScopeTargetingKeys)
	}
	if !strings.Contains(CrossScopeCompletionMergeKeysSQL, "targeting_merge_epoch") {
		t.Fatal("CrossScopeCompletionMergeKeysSQL must bump the targeting merge epoch")
	}
	keys := BuildCrossScopeChangedKeys([]string{" ABC "}, []string{"img:1"}, []string{"repository:repo-1"}, false)
	if keys.Unbounded {
		t.Fatal("bounded keys must not fail open to unbounded")
	}
	if len(keys.Digests) != 1 || keys.Digests[0] != "abc" {
		t.Fatalf("digests = %v, want normalized [abc]", keys.Digests)
	}
	if len(keys.RepositoryIDs) != 1 || keys.RepositoryIDs[0] != "repo-1" {
		t.Fatalf("repository IDs = %v, want [repo-1]", keys.RepositoryIDs)
	}
	if unbounded := BuildCrossScopeChangedKeys(nil, nil, nil, true); !unbounded.Unbounded {
		t.Fatal("unbounded input must fail open to unbounded")
	}
	merged := MergeCrossScopeChangedKeys([]*CrossScopeChangedKeys{keys, nil})
	if !merged.Unbounded {
		t.Fatal("merging with a nil entry must fail open to unbounded")
	}
	merged = MergeCrossScopeChangedKeys([]*CrossScopeChangedKeys{keys, keys})
	if merged.Unbounded || len(merged.Digests) != 1 {
		t.Fatalf("merged = %+v, want one bounded digest", merged)
	}
	interest := BuildCrossScopeInterest(CrossScopeInterestModeUnion, []string{"d"}, nil, nil, false)
	if interest.Mode != CrossScopeInterestModeUnion || !interest.ProducerRelevant {
		t.Fatalf("interest = %+v, want union mode with producer relevance", interest)
	}
	empty := BuildCrossScopeInterest(CrossScopeInterestMode("bogus"), nil, nil, nil, false)
	if empty.Mode != CrossScopeInterestModeReplace || empty.ProducerRelevant {
		t.Fatalf("empty interest = %+v, want replace mode without relevance", empty)
	}
}

// TestMovedReopenVocabulary pins the reopen fingerprint vocabulary moved
// from go/internal/reducer/contract.
func TestMovedReopenVocabulary(t *testing.T) {
	t.Parallel()

	if EmptyResolvedReadFingerprint != "empty-resolved-input" {
		t.Fatalf("EmptyResolvedReadFingerprint = %q, want empty-resolved-input", EmptyResolvedReadFingerprint)
	}
	if DeployableUnitCorrelationLogicVersion != 3 {
		t.Fatalf("DeployableUnitCorrelationLogicVersion = %d, want 3", DeployableUnitCorrelationLogicVersion)
	}
	if ServiceCatalogCorrelationLogicVersion != 1 {
		t.Fatalf("ServiceCatalogCorrelationLogicVersion = %d, want 1", ServiceCatalogCorrelationLogicVersion)
	}
	if KubernetesCorrelationMaterializationLogicVersion != 1 {
		t.Fatalf("KubernetesCorrelationMaterializationLogicVersion = %d, want 1", KubernetesCorrelationMaterializationLogicVersion)
	}
	if KubernetesTopologyMaterializationLogicVersion != 6 {
		t.Fatalf("KubernetesTopologyMaterializationLogicVersion = %d, want 6", KubernetesTopologyMaterializationLogicVersion)
	}
	fingerprint := ResolvedReadFingerprint{RepoIDs: []string{"r1"}, Value: "v"}
	if fingerprint.Value != "v" || len(fingerprint.RepoIDs) != 1 {
		t.Fatal("ResolvedReadFingerprint must carry the normalized read")
	}
	snapshot := AWSDriftReopenSnapshot{ScopeID: "s", GenerationID: "g", ARNIDs: []string{"arn"}, Fingerprint: "f"}
	if snapshot.Fingerprint != "f" {
		t.Fatal("AWSDriftReopenSnapshot must carry its fingerprint")
	}
	epoch := KubernetesTopologyReopenEpoch{EpochCount: 2, EpochFingerprint: "fp"}
	if epoch.EpochCount != 2 {
		t.Fatal("KubernetesTopologyReopenEpoch must alias the identity epoch shape")
	}
}

// TestMovedChangeSignalVocabulary pins the change-signal vocabulary moved
// from go/internal/reducer/contract.
func TestMovedChangeSignalVocabulary(t *testing.T) {
	t.Parallel()

	if EmptyARNInputFingerprint != "empty-arn-input" {
		t.Fatalf("EmptyARNInputFingerprint = %q, want empty-arn-input", EmptyARNInputFingerprint)
	}
	if got := ComputeARNInputFingerprint(nil); got != EmptyARNInputFingerprint {
		t.Fatalf("ComputeARNInputFingerprint(nil) = %q, want the empty value", got)
	}
	first := ComputeARNInputFingerprint(map[string]string{"b": "2", "a": "1"})
	second := ComputeARNInputFingerprint(map[string]string{"a": "1", "b": "2"})
	if first != second || first == "" || first == EmptyARNInputFingerprint {
		t.Fatal("ComputeARNInputFingerprint must be deterministic and non-empty for input")
	}
	if AWSRuntimeDriftLogicVersion != 2 {
		t.Fatalf("AWSRuntimeDriftLogicVersion = %d, want 2", AWSRuntimeDriftLogicVersion)
	}
	if SupplyChainImpactLogicVersion != 1 {
		t.Fatalf("SupplyChainImpactLogicVersion = %d, want 1", SupplyChainImpactLogicVersion)
	}
	if WorkloadMaterializationLogicVersion != 3 {
		t.Fatalf("WorkloadMaterializationLogicVersion = %d, want 3", WorkloadMaterializationLogicVersion)
	}
	if ContainerImageIdentityLogicVersion != 1 {
		t.Fatalf("ContainerImageIdentityLogicVersion = %d, want 1", ContainerImageIdentityLogicVersion)
	}
	if SearchDocumentsLogicVersion != 1 {
		t.Fatalf("SearchDocumentsLogicVersion = %d, want 1", SearchDocumentsLogicVersion)
	}
	diff := DiffARNRecords(map[string]string{"a": "1", "b": "1"}, map[string]string{"b": "2", "c": "1"})
	if !diff.HasChanges() {
		t.Fatal("diff with changes must report changes")
	}
	if len(diff.Added) != 1 || diff.Added[0] != "c" {
		t.Fatalf("added = %v, want [c]", diff.Added)
	}
	if len(diff.Changed) != 1 || diff.Changed[0] != "b" {
		t.Fatalf("changed = %v, want [b]", diff.Changed)
	}
	if len(diff.Removed) != 1 || diff.Removed[0] != "a" {
		t.Fatalf("removed = %v, want [a]", diff.Removed)
	}
	signal := SupplyChainImpactChangeSignal{DirtyCVEIDs: []string{"CVE-1"}}
	if !signal.NeedsRederivation() {
		t.Fatal("non-empty dirty set must need rederivation")
	}
	if got := signal.DirtyKeys(); len(got) != 1 || got[0] != "CVE-1" {
		t.Fatalf("DirtyKeys = %v, want [CVE-1]", got)
	}
	workload := WorkloadMaterializationChangeSignal{RecordedValue: "a", RecordedVersion: 3, CurrentValue: "b", CurrentVersion: 3}
	if !workload.InputChanged() {
		t.Fatal("changed fingerprint must report input changed")
	}
	staleV2 := WorkloadMaterializationChangeSignal{
		RecordedValue: "a", RecordedVersion: 2,
		CurrentValue: "a", CurrentVersion: WorkloadMaterializationLogicVersion,
	}
	if !staleV2.InputChanged() {
		t.Fatal("previously recorded v2 row must reopen under bumped WorkloadMaterializationLogicVersion")
	}
	identity := ContainerImageIdentityChangeSignal{EpochCount: 1, EpochFingerprint: "f"}
	if identity.EpochChanged(identity) {
		t.Fatal("identical epochs must not report a change")
	}
	search := SearchDocumentsChangeSignal{RepoFingerprint: "f", RecordedFingerprint: "f", RecordedVersion: 1, CurrentVersion: 1}
	if search.NeedsReindex() {
		t.Fatal("matching fingerprint with no dirty keys must skip")
	}
	repo := ComputeSearchRepoFingerprint(0, "", nil)
	if repo == "" {
		t.Fatal("empty search repo fingerprint must use the fixed sentinel")
	}
}

// TestMovedCloudAdmissionVocabulary pins the cloud admission vocabulary moved
// from go/internal/reducer/contract.
func TestMovedCloudAdmissionVocabulary(t *testing.T) {
	t.Parallel()

	if CloudAdmissionNotReadyFailureClass != "cloud_admission_not_ready" {
		t.Fatalf("CloudAdmissionNotReadyFailureClass = %q, want cloud_admission_not_ready", CloudAdmissionNotReadyFailureClass)
	}
	if err := ClassifyCloudRetractError(nil); err != nil {
		t.Fatalf("ClassifyCloudRetractError(nil) = %v, want nil", err)
	}
	other := errors.New("boom")
	if err := ClassifyCloudRetractError(other); err != other {
		t.Fatal("ClassifyCloudRetractError must pass unrelated errors through")
	}
	wrapped := errors.Join(errors.New("scopes pending"), ErrCloudAdmissionUndrained)
	classified := ClassifyCloudRetractError(wrapped)
	if !errors.Is(classified, ErrCloudAdmissionUndrained) {
		t.Fatal("ClassifyCloudRetractError must keep the sentinel in the chain")
	}
	provider, prefix := CloudAdmissionFenceScope("reducer/aws-resources", "aws:123456789012")
	if provider != "aws" || prefix != "aws:123456789012" {
		t.Fatalf("CloudAdmissionFenceScope = (%q, %q), want (aws, aws:123456789012)", provider, prefix)
	}
	if provider, _ := CloudAdmissionFenceScope("reducer/unknown", "scope"); provider != "" {
		t.Fatalf("unknown evidence source must fence to the global check, got %q", provider)
	}
}

// TestMovedContainerImageIdentityVocabulary pins the container-image identity
// vocabulary moved from go/internal/reducer/contract.
func TestMovedContainerImageIdentityVocabulary(t *testing.T) {
	t.Parallel()

	if ContainerImageIdentityFactKind != "reducer_container_image_identity" {
		t.Fatalf("ContainerImageIdentityFactKind = %q, want reducer_container_image_identity", ContainerImageIdentityFactKind)
	}
	if ContainerImageIdentityExactDigest != "exact_digest" {
		t.Fatalf("ContainerImageIdentityExactDigest = %q, want exact_digest", ContainerImageIdentityExactDigest)
	}
	if ContainerImageIdentityTagResolved != "tag_resolved" {
		t.Fatalf("ContainerImageIdentityTagResolved = %q, want tag_resolved", ContainerImageIdentityTagResolved)
	}
	if ContainerImageIdentityAmbiguousTag != "ambiguous_tag" {
		t.Fatalf("ContainerImageIdentityAmbiguousTag = %q, want ambiguous_tag", ContainerImageIdentityAmbiguousTag)
	}
	if ContainerImageIdentityUnresolved != "unresolved" {
		t.Fatalf("ContainerImageIdentityUnresolved = %q, want unresolved", ContainerImageIdentityUnresolved)
	}
	if ContainerImageIdentityStaleTag != "stale_tag" {
		t.Fatalf("ContainerImageIdentityStaleTag = %q, want stale_tag", ContainerImageIdentityStaleTag)
	}
	if !errors.Is(errors.Join(errors.New("wrap"), ErrContainerImageIdentityGenerationNotActive), ErrContainerImageIdentityGenerationNotActive) {
		t.Fatal("ErrContainerImageIdentityGenerationNotActive must match through errors.Join")
	}
}
