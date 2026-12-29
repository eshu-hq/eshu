// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type fakeAssetDirtyTriggerEnqueuer struct {
	calls [][]AssetDirtyTrigger
	err   error
}

func (f *fakeAssetDirtyTriggerEnqueuer) EnqueueAssetDirtyTriggers(
	_ context.Context,
	triggers []AssetDirtyTrigger,
) (int64, int64, error) {
	cp := make([]AssetDirtyTrigger, len(triggers))
	copy(cp, triggers)
	f.calls = append(f.calls, cp)
	if f.err != nil {
		return 0, 0, f.err
	}
	return int64(len(triggers)), 0, nil
}

func TestIsAssetDirtyTriggerScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		scope string
		want  bool
	}{
		{"git-repository-scope:repository:acme/api", true},
		{"sbom://acme/service-a", true},
		{"oci_registry:ghcr.io/acme/api", true},
		{"oci-registry:ghcr.io/acme/api", true},
		{"oci://ghcr.io/acme/api", true},
		{"package_registry:npm/foo", true},
		{"package-registry:npm/foo", true},
		{"security_alert:acme/api", true},
		{"security-alert:acme/api", true},
		{"sbom_attestation:acme/api", true},
		{"sbom-attestation:acme/api", true},
		{"scanner-worker:acme/api", true},
		{"scanner_worker:acme/api", true},
		{"image:alpine:3.19", true},
		{"image://ghcr.io/acme/api@sha256:abc", true},
		{"aws-ssm://111111111111/us-east-1", true},
		{"vuln-intel://nvd/cve", false},
		{"vuln-intel://osv/npm/lodash", false},
		{"operator:vulnerability_suppressions", false},
		{"image://derived/sha256:abc", false},
		{"image://derived/tenant/digest", false},
		{"", false},
		{"   ", false},
		{"scope:synthetic", false},
	}
	for _, tc := range cases {
		if got := IsAssetDirtyTriggerScope(tc.scope); got != tc.want {
			t.Errorf("IsAssetDirtyTriggerScope(%q) = %v, want %v", tc.scope, got, tc.want)
		}
	}
}

func TestIsSuppressionInvalidationScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		scope string
		want  bool
	}{
		{"git-repository-scope:repository:acme/api", true},
		{"vulnerability_intelligence:supply-chain-demo:debian-image", true},
		{"scope:synthetic", true},
		{"vuln-intel://nvd/cve", false},
		{"vuln-intel://osv/npm/lodash", false},
		{"operator:vulnerability_suppressions", false},
		{"image://derived/sha256:abc", false},
		{"", false},
		{"   ", false},
	}
	for _, tc := range cases {
		if got := IsSuppressionInvalidationScope(tc.scope); got != tc.want {
			t.Errorf("IsSuppressionInvalidationScope(%q) = %v, want %v", tc.scope, got, tc.want)
		}
	}
}

func TestResolveAssetOwnerScopeID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		scope, repo, want string
	}{
		{"git-repository-scope:repository:r1", "repository:r1", "git-repository-scope:repository:r1"},
		{"sbom://org/app", "", "sbom://org/app"},
		{"oci_registry:ghcr.io/org/app", "", "oci_registry:ghcr.io/org/app"},
		{"package_registry:pypi/pkg", "", "package_registry:pypi/pkg"},
		{"security_alert:org/app", "repository:r1", "security_alert:org/app"},
		{"sbom_attestation:org/app", "", "sbom_attestation:org/app"},
		{"sbom-attestation:org/app", "", "sbom-attestation:org/app"},
		{"scanner-worker:org/img", "", "scanner-worker:org/img"},
		{"scanner_worker:org/img", "", "scanner_worker:org/img"},
		{"image:alpine:3.19", "", "image:alpine:3.19"},
		{"image://ghcr.io/org/app@sha256:123", "", "image://ghcr.io/org/app@sha256:123"},
		{"aws-ssm://111111111111/us-east-1", "", "aws-ssm://111111111111/us-east-1"},
		{"vuln-intel://nvd/cve", "repository:r1", "git-repository-scope:repository:r1"},
		{"vuln-intel://nvd/cve", "git-repository-scope:repository:r1", "git-repository-scope:repository:r1"},
		{"vuln-intel://nvd/cve", "", ""},
		{"operator:vulnerability_suppressions", "repository:r1", ""},
		{"image://derived/sha256:deadbeef", "repository:r1", ""},
		{"scope:synthetic", "repository:r1", ""},
	}
	for _, tc := range cases {
		if got := ResolveAssetOwnerScopeID(tc.scope, tc.repo); got != tc.want {
			t.Errorf("ResolveAssetOwnerScopeID(%q, %q) = %q, want %q", tc.scope, tc.repo, got, tc.want)
		}
	}
}

func TestEmitShadowAssetDirtyTriggers(t *testing.T) {
	t.Parallel()

	enqueuer := &fakeAssetDirtyTriggerEnqueuer{}
	handler := SupplyChainImpactHandler{AssetDirtyTriggers: enqueuer}
	intent := reducercontract.Intent{ScopeID: "vuln-intel://nvd/cve"}

	handler.emitShadowAssetDirtyTriggers(context.Background(), intent, []string{
		"sbom://tenant-a/img",
		"vuln-intel://osv/npm/lodash",
		"git-repository-scope:repository:r2",
		"operator:vulnerability_suppressions",
		"git-repository-scope:repository:r1",
		"git-repository-scope:repository:r2",
		"image://derived/sha256:abc",
	}, fanout.FanOutCauseAdvisory)

	if len(enqueuer.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(enqueuer.calls))
	}
	want := []AssetDirtyTrigger{
		{AssetScopeID: "git-repository-scope:repository:r1", TriggerReason: fanout.FanOutCauseAdvisory, SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "git-repository-scope:repository:r2", TriggerReason: fanout.FanOutCauseAdvisory, SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "sbom://tenant-a/img", TriggerReason: fanout.FanOutCauseAdvisory, SourceScopeID: "vuln-intel://nvd/cve"},
	}
	if !reflect.DeepEqual(enqueuer.calls[0], want) {
		t.Fatalf("triggers = %+v, want %+v", enqueuer.calls[0], want)
	}

	// Non-vuln-intel source scope must not emit shadow triggers.
	handler.emitShadowAssetDirtyTriggers(
		context.Background(),
		reducercontract.Intent{ScopeID: "git-repository-scope:repository:r1"},
		[]string{"git-repository-scope:repository:r2"},
		fanout.FanOutCausePackageEvidence,
	)
	if len(enqueuer.calls) != 1 {
		t.Fatalf("non-vuln-intel scope emitted triggers: calls = %d, want 1", len(enqueuer.calls))
	}

	// Error from enqueuer is swallowed (non-blocking shadow path).
	errEnqueuer := &fakeAssetDirtyTriggerEnqueuer{err: errors.New("db unavailable")}
	errHandler := SupplyChainImpactHandler{AssetDirtyTriggers: errEnqueuer}
	errHandler.emitShadowAssetDirtyTriggers(context.Background(), intent, []string{"git-repository-scope:repository:r1"}, fanout.FanOutCauseEPSS)
	if len(errEnqueuer.calls) != 1 {
		t.Fatalf("error path did not invoke enqueuer")
	}
}

// TestSupplyChainImpactHandlerVulnIntelPassPopulatesShadowAssetDirtyTriggers
// exercises the full SupplyChainImpactHandler.Handle -> fanOutHolders ->
// emitShadowAssetDirtyTriggers seam (#11943 Stage 1), proving a vuln-intel://
// pass enqueues only sorted asset-scoped holders and never fails the pass when
// the dark/shadow store returns an error.
func TestSupplyChainImpactHandlerVulnIntelPassPopulatesShadowAssetDirtyTriggers(t *testing.T) {
	t.Parallel()

	holders := []string{
		"sbom://tenant-a/service-1",
		"vuln-intel://osv/npm/lodash",
		"git-repository-scope:repository:r2",
		fanOutOperatorScope,
		"git-repository-scope:repository:r1",
		"image://derived/sha256:deadbeef",
		"oci_registry:ghcr.io/tenant-a/app",
	}
	port := &stubFanOut{holders: holders}
	writer := &changeWriter{result: SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-9001"}}}
	enqueuer := &fakeAssetDirtyTriggerEnqueuer{}
	handler := fanOutHandler(port, writer, nil)
	handler.AssetDirtyTriggers = enqueuer

	if _, err := handler.Handle(context.Background(), fanOutIntent(1, nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(enqueuer.calls) != 1 {
		t.Fatalf("AssetDirtyTriggers calls = %d, want 1", len(enqueuer.calls))
	}
	want := []AssetDirtyTrigger{
		{AssetScopeID: "git-repository-scope:repository:r1", TriggerReason: fanout.FanOutCauseMixed, SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "git-repository-scope:repository:r2", TriggerReason: fanout.FanOutCauseMixed, SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "oci_registry:ghcr.io/tenant-a/app", TriggerReason: fanout.FanOutCauseMixed, SourceScopeID: "vuln-intel://nvd/cve"},
		{AssetScopeID: "sbom://tenant-a/service-1", TriggerReason: fanout.FanOutCauseMixed, SourceScopeID: "vuln-intel://nvd/cve"},
	}
	if !reflect.DeepEqual(enqueuer.calls[0], want) {
		t.Fatalf("enqueued shadow triggers = %+v, want %+v", enqueuer.calls[0], want)
	}

	// Non-blocking guarantee: an enqueuer error must not fail Handle().
	errPort := &stubFanOut{holders: []string{"git-repository-scope:repository:r1"}}
	errEnqueuer := &fakeAssetDirtyTriggerEnqueuer{err: errors.New("dirty triggers store unavailable")}
	errHandler := fanOutHandler(errPort, writer, nil)
	errHandler.AssetDirtyTriggers = errEnqueuer
	if _, err := errHandler.Handle(context.Background(), fanOutIntent(1, nil)); err != nil {
		t.Fatalf("Handle() failed on shadow trigger error: %v", err)
	}
	if len(errEnqueuer.calls) != 1 {
		t.Fatalf("error-path AssetDirtyTriggers calls = %d, want 1", len(errEnqueuer.calls))
	}
}
