// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

type fakeTargetStore struct {
	lookupResult pgscanner.AuthorizedTargetResult
	lookupErr    error
	lookupCalls  int
	lastLookup   pgscanner.LookupTargetRequest

	recordReceipt string
	recordErr     error
	recordCalls   int
	lastRecord    pgscanner.RecordScanResultRequest
}

func (f *fakeTargetStore) LookupAuthorizedTarget(_ context.Context, req pgscanner.LookupTargetRequest) (pgscanner.AuthorizedTargetResult, error) {
	f.lookupCalls++
	f.lastLookup = req
	if f.lookupErr != nil {
		return pgscanner.AuthorizedTargetResult{}, f.lookupErr
	}
	return f.lookupResult, nil
}

func (f *fakeTargetStore) RecordScanResult(_ context.Context, req pgscanner.RecordScanResultRequest) (string, error) {
	f.recordCalls++
	f.lastRecord = req
	if f.recordErr != nil {
		return "", f.recordErr
	}
	if f.recordReceipt != "" {
		return f.recordReceipt, nil
	}
	return req.ResultReceiptID, nil
}

func sampleImageWorkItem() workflow.WorkItem {
	return workflow.WorkItem{
		WorkItemID:          "wi-scan-1",
		RunID:               "run-scan-1",
		CollectorKind:       scope.CollectorScannerWorker,
		CollectorInstanceID: "scanner-1",
		ScopeID:             "image://derived/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		TenantID:            "tenant-1",
		WorkspaceID:         "ws-1",
		SubjectClass:        "workload",
		PolicyRevisionHash:  "policy-hash-1",
		GenerationID:        "gen-scan-1",
		CurrentClaimID:      "claim-1",
		CurrentFencingToken: 7,
		CurrentOwnerID:      "worker-1",
	}
}

func sampleAuthorizedResult() pgscanner.AuthorizedTargetResult {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	return pgscanner.AuthorizedTargetResult{
		BindingID:       "binding-1",
		AuthorityVector: json.RawMessage(`{"producer_grant_epoch":2,"scanner_instance_epoch":3}`),
		Target: vulnconfig.ScannerImageTarget{
			WorkItemID:             "wi-scan-1",
			ScanTargetID:           sampleImageWorkItem().ScopeID,
			AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
			TenantID:               "tenant-1",
			WorkspaceID:            "ws-1",
			SubjectClass:           "workload",
			PolicyRevisionHash:     "policy-hash-1",
			AuthorizationDomain:    "prod-acr",
			ManifestDigest:         digest,
			RegistryDomainConfig:   json.RawMessage(`{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}`),
			Sources: []vulnconfig.ScannerImageSourceBinding{{
				SourceObservationID:       101,
				SourceCollectorInstanceID: "k8s-1",
				SourceScopeID:             "kubernetes://prod",
				SourceGenerationID:        "src-gen-1",
				Registry:                  "registry.example.invalid",
				Repository:                "team/app",
				RuntimeDigest:             digest,
				RuntimeDigestKind:         vulnconfig.ScannerRuntimeDigestManifest,
				RuntimeImageReference:     "registry.example.invalid/team/app@" + digest,
				ManifestVerificationID:    "ver-1",
			}},
		},
	}
}

func TestIsDerivedImageScopeAndExtractRegistryDomainsJSON(t *testing.T) {
	t.Parallel()

	if !IsDerivedImageScope("image://derived/abc") || !IsDerivedImageScope("  image://derived/abc  ") {
		t.Fatal("valid derived image scope reported false")
	}
	for _, nonImage := range []string{"", "image://derived/", "go-reachability://repo", "oci-registry://ghcr.io/org"} {
		if IsDerivedImageScope(nonImage) {
			t.Fatalf("IsDerivedImageScope(%q) = true, want false", nonImage)
		}
	}

	if got, err := ExtractRegistryDomainsJSON(nil); err != nil || got != nil {
		t.Fatalf("ExtractRegistryDomainsJSON(nil) = (%q, %v), want (nil, nil)", got, err)
	}
	if got, err := ExtractRegistryDomainsJSON(map[string]any{"other": true}); err != nil || got != nil {
		t.Fatalf("ExtractRegistryDomainsJSON(absent) = (%q, %v), want (nil, nil)", got, err)
	}
	if got, err := ExtractRegistryDomainsJSON(map[string]any{"registry_domains": nil}); err != nil || got != nil {
		t.Fatalf("ExtractRegistryDomainsJSON(nil value) = (%q, %v), want (nil, nil)", got, err)
	}
	if _, err := ExtractRegistryDomainsJSON(map[string]any{"registry_domains": map[string]any{"bad": "object"}}); err == nil {
		t.Fatal("object registry_domains succeeded, want error")
	}
	if _, err := ExtractRegistryDomainsJSON(map[string]any{"registry_domains": func() {}}); err == nil {
		t.Fatal("unmarshalable registry_domains succeeded, want error")
	}
	raw, err := ExtractRegistryDomainsJSON(map[string]any{
		"registry_domains": []any{map[string]any{"authorization_domain": "prod-acr", "registry": "registry.example.invalid"}},
	})
	if err != nil || !strings.Contains(string(raw), `"prod-acr"`) {
		t.Fatalf("ExtractRegistryDomainsJSON(valid) = (%q, %v)", raw, err)
	}
}

func TestDerivedImageTargetResolverAllPaths(t *testing.T) {
	t.Parallel()

	domains := []byte(`[{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}]`)
	item := sampleImageWorkItem()

	// Non-image scope returns nil, nil with zero store calls.
	store := &fakeTargetStore{lookupResult: sampleAuthorizedResult()}
	nonImage := item
	nonImage.ScopeID = "go-reachability://repository:r_1"
	got, err := DerivedImageTargetResolver(store, domains)(context.Background(), nonImage)
	if err != nil || got != nil || store.lookupCalls != 0 {
		t.Fatalf("non-image = (%v, %v, calls=%d), want (nil, nil, 0)", got, err, store.lookupCalls)
	}

	// Happy path delivers full verified target map.
	got, err = DerivedImageTargetResolver(store, domains)(context.Background(), item)
	if err != nil {
		t.Fatalf("happy path error = %v", err)
	}
	if store.lookupCalls != 1 || store.lastLookup.WorkItemID != item.WorkItemID || store.lastLookup.ClaimID != item.CurrentClaimID || store.lastLookup.FencingToken != item.CurrentFencingToken {
		t.Fatalf("unexpected lookup request = %+v (calls=%d)", store.lastLookup, store.lookupCalls)
	}
	if got["scope_id"] != item.ScopeID || got["binding_id"] != "binding-1" || got["authorization_domain"] != "prod-acr" {
		t.Fatalf("encoded target = %v", got)
	}
	sources, ok := got["sources"].([]map[string]any)
	if !ok || len(sources) != 1 || sources[0]["source_observation_id"] != int64(101) || sources[0]["manifest_verification_id"] != "ver-1" {
		t.Fatalf("encoded sources = %v", got["sources"])
	}
	if _, ok := got["registry_domain_config"].(map[string]any); !ok {
		t.Fatalf("registry_domain_config = %T, want decoded map", got["registry_domain_config"])
	}
	if _, ok := got["authority_vector"].(map[string]any); !ok {
		t.Fatalf("authority_vector = %T, want decoded map", got["authority_vector"])
	}

	// Nil store, empty domains, and invalid claim identity fail closed (terminal).
	if _, err := DerivedImageTargetResolver(nil, domains)(context.Background(), item); !errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("nil store error = %v, want terminal transport sentinel", err)
	}
	if _, err := DerivedImageTargetResolver(store, nil)(context.Background(), item); !errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("empty domains error = %v, want terminal transport sentinel", err)
	}
	badItem := item
	badItem.CurrentFencingToken = 0
	if _, err := DerivedImageTargetResolver(store, domains)(context.Background(), badItem); !errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("invalid item error = %v, want terminal transport sentinel", err)
	}

	// Authority denial maps to terminal transport sentinel; transient DB fault stays retryable.
	deniedStore := &fakeTargetStore{lookupErr: pgscanner.ErrTargetNotAuthorized}
	if _, err := DerivedImageTargetResolver(deniedStore, domains)(context.Background(), item); !errors.Is(err, collector.ErrSlotScopeTransport) || !errors.Is(err, pgscanner.ErrTargetNotAuthorized) {
		t.Fatalf("denied error = %v, want wrapped transport + unauthorized", err)
	}
	dbFault := errors.New("postgres timeout")
	faultStore := &fakeTargetStore{lookupErr: dbFault}
	if _, err := DerivedImageTargetResolver(faultStore, domains)(context.Background(), item); !errors.Is(err, dbFault) || errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("transient fault error = %v, want retryable dbFault", err)
	}

	// Malformed JSON in RegistryDomainConfig or AuthorityVector fails closed.
	badDomain := sampleAuthorizedResult()
	badDomain.Target.RegistryDomainConfig = json.RawMessage(`{broken`)
	if _, err := DerivedImageTargetResolver(&fakeTargetStore{lookupResult: badDomain}, domains)(context.Background(), item); !errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("bad domain config error = %v, want terminal sentinel", err)
	}
	badVector := sampleAuthorizedResult()
	badVector.AuthorityVector = json.RawMessage(`{broken`)
	if _, err := DerivedImageTargetResolver(&fakeTargetStore{lookupResult: badVector}, domains)(context.Background(), item); !errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("bad authority vector error = %v, want terminal sentinel", err)
	}
}

func TestOutcomeRecorderAllPaths(t *testing.T) {
	t.Parallel()

	domains := []byte(`[{"authorization_domain":"prod-acr","registry":"registry.example.invalid"}]`)
	if _, err := NewOutcomeRecorder(nil, domains, nil); err == nil {
		t.Fatal("NewOutcomeRecorder(nil) succeeded, want error")
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	store := &fakeTargetStore{}
	recorder, err := NewOutcomeRecorder(store, domains, logger)
	if err != nil {
		t.Fatalf("NewOutcomeRecorder() error = %v", err)
	}

	item := sampleImageWorkItem()
	completed := extensionhost.ClaimOutcome{Item: item, State: sdkcollector.ResultComplete}
	if err := recorder.RecordClaimOutcome(context.Background(), completed); err != nil || store.recordCalls != 0 {
		t.Fatalf("RecordClaimOutcome() = (%v, calls=%d), want (nil, 0)", err, store.recordCalls)
	}

	// Non-image and non-completed outcomes are ignored.
	otherOutcome := extensionhost.ClaimOutcome{
		Item:  workflow.WorkItem{ScopeID: "go-reachability://repo"},
		State: sdkcollector.ResultComplete,
	}
	if err := recorder.RecordClaimCommitted(context.Background(), otherOutcome); err != nil || store.recordCalls != 0 {
		t.Fatalf("non-image commit = (%v, calls=%d), want (nil, 0)", err, store.recordCalls)
	}
	failedOutcome := extensionhost.ClaimOutcome{Item: item, State: sdkcollector.ResultRetryable}
	if err := recorder.RecordClaimCommitted(context.Background(), failedOutcome); err != nil || store.recordCalls != 0 {
		t.Fatalf("non-completed commit = (%v, calls=%d), want (nil, 0)", err, store.recordCalls)
	}

	// Refused commit logs warning and writes no receipt.
	if err := recorder.RecordClaimRefused(context.Background(), otherOutcome, collector.CommitRefusal{Reason: "noop"}); err != nil {
		t.Fatalf("non-image refusal error = %v", err)
	}
	if err := recorder.RecordClaimRefused(context.Background(), completed, collector.CommitRefusal{Reason: "destructive_successor_refused"}); err != nil || store.recordCalls != 0 {
		t.Fatalf("image refusal = (%v, calls=%d), want (nil, 0)", err, store.recordCalls)
	}
	if !strings.Contains(logBuf.String(), "scanner image scan receipt skipped on refused commit") {
		t.Fatalf("expected refusal log, got %q", logBuf.String())
	}

	// Missing registry_domains on recorder returns error.
	noDomainsRecorder, err := NewOutcomeRecorder(store, nil, nil)
	if err != nil {
		t.Fatalf("NewOutcomeRecorder(no domains) error = %v", err)
	}
	if err := noDomainsRecorder.RecordClaimCommitted(context.Background(), completed); err == nil {
		t.Fatal("commit without registry_domains succeeded, want error")
	}

	// Happy path records deterministic receipt and logs info.
	if err := recorder.RecordClaimCommitted(context.Background(), completed); err != nil {
		t.Fatalf("RecordClaimCommitted() error = %v", err)
	}
	wantReceipt := "scanner-receipt:wi-scan-1:claim-1:7"
	if ReceiptIDForWorkItem(item) != wantReceipt || store.recordCalls != 1 || store.lastRecord.ResultReceiptID != wantReceipt {
		t.Fatalf("recorded receipt = %q (calls=%d), want %q", store.lastRecord.ResultReceiptID, store.recordCalls, wantReceipt)
	}
	if !strings.Contains(logBuf.String(), "scanner image scan receipt recorded") {
		t.Fatalf("expected recorded info log, got %q", logBuf.String())
	}

	// Store failure returns wrapped error and logs warning.
	wantErr := errors.New("receipt write failed")
	failStore := &fakeTargetStore{recordErr: wantErr}
	failRecorder, err := NewOutcomeRecorder(failStore, domains, logger)
	if err != nil {
		t.Fatalf("NewOutcomeRecorder(failStore) error = %v", err)
	}
	if err := failRecorder.RecordClaimCommitted(context.Background(), completed); !errors.Is(err, wantErr) {
		t.Fatalf("RecordClaimCommitted(err) = %v, want %v", err, wantErr)
	}
	if !strings.Contains(logBuf.String(), "scanner image scan receipt record failed") {
		t.Fatalf("expected failure warn log, got %q", logBuf.String())
	}
}
