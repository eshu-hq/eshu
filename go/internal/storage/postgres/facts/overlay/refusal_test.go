// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
)

func TestManifestAndCrossplaneRefusals(t *testing.T) {
	t.Parallel()

	if err := ManifestRefusal("plain", nil); err != nil {
		t.Fatalf("ManifestRefusal(nil) = %v, want nil", err)
	}
	if err := CrossplaneRefusal("xrd", nil); err != nil {
		t.Fatalf("CrossplaneRefusal(nil) = %v, want nil", err)
	}

	target := Target{
		ScopeID:      "scope-1",
		GenerationID: "gen-delta",
		Commits:      deltachain.CommitsFor("sha-base-secret", "sha-union-secret"),
	}
	nonProbe := Refusal{Target: target, Outcome: BaseMissing}

	mErr := ManifestRefusal("plain", []Refusal{nonProbe})
	var mRef *ManifestDeltaBaseRefusedError
	if !errors.As(mErr, &mRef) {
		t.Fatalf("ManifestRefusal err = %v, want *ManifestDeltaBaseRefusedError", mErr)
	}
	if mRef.Retryable() || mRef.FailureClass() != ManifestDependencyDeltaBaseRefusedFailureClass {
		t.Fatalf("ManifestDeltaBaseRefusedError = (%v, %q)", mRef.Retryable(), mRef.FailureClass())
	}
	if mRef.ScopeID != "scope-1" || mRef.GenerationID != "gen-delta" || mRef.Read != "plain" ||
		mRef.Outcome != BaseMissing || mRef.BaselineCommitSHA != "sha-base-secret" || mRef.UnionBaseCommitSHA != "sha-union-secret" {
		t.Fatalf("ManifestDeltaBaseRefusedError fields = %+v", mRef)
	}
	if strings.Contains(mRef.Error(), "sha-base-secret") || strings.Contains(mRef.Error(), "sha-union-secret") || !strings.Contains(mRef.Error(), "scope-1") {
		t.Fatalf("ManifestDeltaBaseRefusedError.Error() = %q", mRef.Error())
	}

	cErr := CrossplaneRefusal("claim", []Refusal{nonProbe})
	var cRef *CrossplaneDeltaBaseRefusedError
	if !errors.As(cErr, &cRef) {
		t.Fatalf("CrossplaneRefusal err = %v, want *CrossplaneDeltaBaseRefusedError", cErr)
	}
	if cRef.Retryable() || cRef.FailureClass() != CrossplaneDeltaBaseRefusedFailureClass {
		t.Fatalf("CrossplaneDeltaBaseRefusedError = (%v, %q)", cRef.Retryable(), cRef.FailureClass())
	}
	if strings.Contains(cRef.Error(), "sha-base-secret") || !strings.Contains(cRef.Error(), "claim") {
		t.Fatalf("CrossplaneDeltaBaseRefusedError.Error() = %q", cRef.Error())
	}

	// Probe error wins over an earlier non-probe refusal and is retryable.
	probeCause := errors.New("probe timeout")
	probe := Refusal{Target: Target{ScopeID: "scope-2", GenerationID: "gen-2"}, Outcome: BaseMissing, ProbeErr: probeCause}

	mProbeErr := ManifestRefusal("maven_family", []Refusal{nonProbe, probe})
	if !errors.Is(mProbeErr, probeCause) {
		t.Fatalf("ManifestRefusal probe err = %v, want unwrap %v", mProbeErr, probeCause)
	}
	var mProbe *manifestDeltaBaseProbeError
	if !errors.As(mProbeErr, &mProbe) || !mProbe.Retryable() || !strings.Contains(mProbe.Error(), "scope-2") {
		t.Fatalf("manifest probe err = %v", mProbeErr)
	}

	cProbeErr := CrossplaneRefusal("xrd", []Refusal{nonProbe, probe})
	if !errors.Is(cProbeErr, probeCause) {
		t.Fatalf("CrossplaneRefusal probe err = %v, want unwrap %v", cProbeErr, probeCause)
	}
	var cProbe *crossplaneDeltaBaseProbeError
	if !errors.As(cProbeErr, &cProbe) || !cProbe.Retryable() || !strings.Contains(cProbe.Error(), "scope-2") {
		t.Fatalf("crossplane probe err = %v", cProbeErr)
	}
}
