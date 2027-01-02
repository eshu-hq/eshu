// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

func coreManifest() conformance.Manifest {
	return testManifest(testProducer, []string{"Workload"}, []string{"DEPENDS_ON"}, nil)
}

func TestInstallGateGrantMatrix(t *testing.T) {
	t.Parallel()
	label := liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")
	edge := liveGrant(reducercontract.ReducerSurfaceEdgeType, "DEPENDS_ON")

	expired := label
	expired.ExpiresAt = testNow.Add(-time.Second)
	revoked := label
	revoked.Revoked = true
	wrongVersion := label
	wrongVersion.Version = "9.9.9"
	wrongProducer := label
	wrongProducer.ProducerID = "dev.other.widgets"

	tests := []struct {
		name   string
		source GrantSource
		reason reducercontract.GrantReason
	}{
		{"live grants allow", staticGrants{grants: []reducercontract.ReducerGrant{label, edge}}, ""},
		{"missing grants deny", staticGrants{}, reducercontract.GrantReasonNoMatchingGrant},
		{"expired grant denies", staticGrants{grants: []reducercontract.ReducerGrant{expired, edge}}, reducercontract.GrantReasonExpired},
		{"revoked grant denies", staticGrants{grants: []reducercontract.ReducerGrant{revoked, edge}}, reducercontract.GrantReasonRevoked},
		{"wrong version denies", staticGrants{grants: []reducercontract.ReducerGrant{wrongVersion, edge}}, reducercontract.GrantReasonNoMatchingGrant},
		{"wrong producer denies", staticGrants{grants: []reducercontract.ReducerGrant{wrongProducer, edge}}, reducercontract.GrantReasonNoMatchingGrant},
		{"unreadable store denies", staticGrants{err: errors.New("disk on fire")}, reducercontract.GrantReasonGrantsUnreadable},
		{"nil source denies", nil, reducercontract.GrantReasonGrantsUnreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckInstall(InstallRequest{Manifest: coreManifest(), Grants: tt.source, Now: testNow})
			assertDecision(t, err, StageInstall, tt.reason)
		})
	}
}

func assertDecision(t *testing.T, err error, stage Stage, reason reducercontract.GrantReason) {
	t.Helper()
	if reason == "" {
		if err != nil {
			t.Fatalf("want allow, got %v", err)
		}
		return
	}
	var denied *GrantDeniedError
	if !errors.As(err, &denied) || !errors.Is(err, ErrGrantDenied) {
		t.Fatalf("want GrantDeniedError, got %v", err)
	}
	if denied.Reason != reason || denied.Stage != stage {
		t.Fatalf("denied = stage %s reason %s, want %s %s", denied.Stage, denied.Reason, stage, reason)
	}
}

func TestInstallGateNamespacedNeedsNoGrantButUnreadableStoreStillDenies(t *testing.T) {
	t.Parallel()
	manifest := testManifest(testProducer,
		[]string{"dev_acme_widgets_Widget"}, []string{"dev_acme_widgets_OWNS"}, []string{"dev.acme.widgets.stale"})
	if err := CheckInstall(InstallRequest{Manifest: manifest, Grants: staticGrants{}, Now: testNow}); err != nil {
		t.Fatalf("namespaced-only manifest with zero grants must install: %v", err)
	}
	err := CheckInstall(InstallRequest{Manifest: manifest, Grants: staticGrants{err: errors.New("corrupt")}, Now: testNow})
	assertDecision(t, err, StageInstall, reducercontract.GrantReasonGrantsUnreadable)
}

func TestInstallGateDeniesSurfaceOutsideCoreAndPrefix(t *testing.T) {
	t.Parallel()
	for _, manifest := range []conformance.Manifest{
		testManifest(testProducer, []string{"Service"}, nil, nil),
		testManifest(testProducer, nil, []string{"OWNS"}, nil),
		testManifest(testProducer, nil, nil, []string{"dev.other.widgets.stale"}),
		testManifest(testProducer, []string{"dev_other_widgets_Widget"}, nil, nil),
	} {
		err := CheckInstall(InstallRequest{Manifest: manifest, Grants: staticGrants{}, Now: testNow})
		assertDecision(t, err, StageInstall, ReasonNotNamespaced)
	}
}

func TestInstallGateRejectsNamespaceCollisionBetweenProducers(t *testing.T) {
	t.Parallel()
	// "dev.acme-widgets" and "dev.acme.widgets" derive the same prefix.
	other := testManifest("dev.acme-widgets", []string{"dev_acme_widgets_Widget"}, nil, nil)
	mine := testManifest(testProducer, []string{"dev_acme_widgets_Widget"}, nil, nil)
	err := CheckInstall(InstallRequest{Manifest: mine, Installed: []conformance.Manifest{other}, Grants: staticGrants{}, Now: testNow})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("want ErrConfig collision, got %v", err)
	}
	// Re-installing the same producer (an upgrade) is not a collision.
	if err := CheckInstall(InstallRequest{Manifest: mine, Installed: []conformance.Manifest{mine}, Grants: staticGrants{}, Now: testNow}); err != nil {
		t.Fatalf("upgrade of the same producer must not collide: %v", err)
	}
}

func TestInstallGateRejectsInvalidManifestAndProducer(t *testing.T) {
	t.Parallel()
	bad := coreManifest()
	bad.Spec.ComponentType = "collector"
	if err := CheckInstall(InstallRequest{Manifest: bad, Grants: staticGrants{}, Now: testNow}); !errors.Is(err, ErrConfig) {
		t.Fatalf("want ErrConfig, got %v", err)
	}
	digitLed := testManifest("9widgets", []string{"Workload"}, nil, nil)
	if err := CheckInstall(InstallRequest{Manifest: digitLed, Grants: staticGrants{}, Now: testNow}); !errors.Is(err, ErrConfig) {
		t.Fatalf("digit-led producer id must be rejected: %v", err)
	}
}

func TestGateObserverSeesEveryDecision(t *testing.T) {
	t.Parallel()
	var seen []Decision
	manifest := testManifest(testProducer, []string{"Workload", "dev_acme_widgets_Widget"}, nil, nil)
	_ = CheckInstall(InstallRequest{
		Manifest: manifest, Grants: staticGrants{}, Now: testNow,
		Observer: func(d Decision) { seen = append(seen, d) },
	})
	if len(seen) != 2 {
		t.Fatalf("decisions = %d, want 2: %+v", len(seen), seen)
	}
	byClass := map[SurfaceClass]Decision{}
	for _, d := range seen {
		byClass[d.Class] = d
	}
	if d := byClass[SurfaceCore]; d.Allowed || d.Reason != reducercontract.GrantReasonNoMatchingGrant {
		t.Fatalf("core decision = %+v", d)
	}
	if d := byClass[SurfaceNamespaced]; !d.Allowed || d.Reason != ReasonNamespaced {
		t.Fatalf("namespaced decision = %+v", d)
	}
}

func TestClaimGateChecksDomainAndScope(t *testing.T) {
	t.Parallel()
	g := grantGate{source: staticGrants{grants: []reducercontract.ReducerGrant{liveGrant(reducercontract.ReducerSurfaceLabel, "Workload")}}}
	refs := []surfaceRef{{reducercontract.ReducerSurfaceLabel, "Workload"}}
	producer := producerIdent{ID: testProducer, Version: testVersion}

	if err := g.check(StageEmission, producer, claimBinding{Domain: testDomain, ScopeKind: testScope}, refs, testNow); err != nil {
		t.Fatalf("matching claim denied: %v", err)
	}
	err := g.check(StageEmission, producer, claimBinding{Domain: "other_domain", ScopeKind: testScope}, refs, testNow)
	assertDecision(t, err, StageEmission, reducercontract.GrantReasonDomainMismatch)
	err = g.check(StageEmission, producer, claimBinding{Domain: testDomain, ScopeKind: "account"}, refs, testNow)
	assertDecision(t, err, StageEmission, reducercontract.GrantReasonScopeMismatch)
	err = g.check(StageEmission, producer, claimBinding{Domain: testDomain, ScopeKind: testScope}, refs, testNow.Add(48*time.Hour))
	assertDecision(t, err, StageEmission, reducercontract.GrantReasonExpired)
}
