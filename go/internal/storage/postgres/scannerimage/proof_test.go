// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// Two bindings for one observation that disagree on any pinned field
// are a conflicting duplicate: the plan is dropped before any database
// proof runs, the skip is recorded under the shared schedule reason
// for the target's authorization domain, and the plan carries no
// sources into admission.
func TestProvePlanSourcesDropsConflictingDuplicate(t *testing.T) {
	t.Parallel()

	plan := &admissionPlan{
		target: vulnconfig.ScannerImageTarget{
			ScanTargetID:        "scan-target-1",
			AuthorizationDomain: "registry.example.test",
			Sources: []vulnconfig.ScannerImageSourceBinding{
				{SourceObservationID: 7, Registry: "registry.example.test", Repository: "app/one"},
				{SourceObservationID: 7, Registry: "registry.example.test", Repository: "app/two"},
			},
		},
	}
	drop, skipped, err := provePlanSources(
		context.Background(), nil, []*admissionPlan{plan},
		vulnconfig.RunningImageDiscoveryRequest{}, InstanceAuthority{},
	)
	if err != nil {
		t.Fatalf("provePlanSources() error = %v, want nil (conflict is a skip, not a failure)", err)
	}
	if !drop[plan] {
		t.Fatal("conflicting plan was not dropped")
	}
	if got := skipped[schedule.DerivedTargetSkipReasonConflictingDuplicate]["registry.example.test"]; got != 1 {
		t.Fatalf("conflicting-duplicate skips = %v, want one for the authorization domain", skipped)
	}
	if plan.target.Sources != nil || len(plan.bindingIDs) != 0 {
		t.Fatalf("dropped plan sources/bindings = (%v, %v), want cleared", plan.target.Sources, plan.bindingIDs)
	}
}

// Admission upserts run in scan-target order so concurrent preparers
// lock targets in the same order; sortedPlans must be a total order
// over the plan set regardless of map iteration order.
func TestSortedPlansOrdersByScanTargetID(t *testing.T) {
	t.Parallel()

	plans := map[string]*admissionPlan{
		"scan-target-c": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-c"}},
		"scan-target-a": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-a"}},
		"scan-target-b": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-b"}},
	}
	ordered := sortedPlans(plans)
	if len(ordered) != 3 {
		t.Fatalf("sortedPlans() returned %d plans, want 3", len(ordered))
	}
	for i, want := range []string{"scan-target-a", "scan-target-b", "scan-target-c"} {
		if ordered[i].target.ScanTargetID != want {
			t.Fatalf("sortedPlans()[%d] = %q, want %q", i, ordered[i].target.ScanTargetID, want)
		}
	}
}

func TestUpsertTargetAndBindingsPassesVerificationOnlyForConfigDigest(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		digestKind vulnconfig.ScannerRuntimeDigestKind
		wantID     any
		wantEpoch  any
	}{
		{
			name:       "config digest binds manifest verification",
			digestKind: vulnconfig.ScannerRuntimeDigestConfig,
			wantID:     "verify-123",
			wantEpoch:  int64(9),
		},
		{
			name:       "manifest digest leaves verification nil",
			digestKind: vulnconfig.ScannerRuntimeDigestManifest,
			wantID:     nil,
			wantEpoch:  nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tx := &fake.ExecQueryer{}
			plan := &admissionPlan{
				item: workflow.WorkItem{CollectorInstanceID: "scanner-1"},
				target: vulnconfig.ScannerImageTarget{
					ScanTargetID:           "scan-target-1",
					AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
					AuthorizationDomain:    "registry.example.test",
					ManifestDigest:         "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					PolicyRevisionHash:     "policy-hash-1",
					Sources: []vulnconfig.ScannerImageSourceBinding{
						{
							SourceObservationID:       7,
							SourceCollectorInstanceID: "k8s-1",
							SourceScopeID:             "kubernetes://prod",
							SourceGenerationID:        "gen-1",
							Registry:                  "registry.example.test",
							Repository:                "team/app",
							RuntimeDigest:             "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
							RuntimeDigestKind:         tc.digestKind,
							RuntimeImageReference:     "registry.example.test/team/app:v1",
							ManifestVerificationID:    "verify-123",
						},
					},
				},
				proofs: map[int64]sourceProof{
					7: {
						sourcePayloadHash:         "payload-hash",
						domainConfigHash:          "domain-hash",
						manifestVerificationEpoch: 9,
					},
				},
			}
			if err := upsertTargetAndBindings(context.Background(), tx, plan); err != nil {
				t.Fatalf("upsertTargetAndBindings() error = %v, want nil", err)
			}
			if len(tx.Execs) != 2 {
				t.Fatalf("len(tx.Execs) = %d, want 2 (target + binding)", len(tx.Execs))
			}
			args := tx.Execs[1].Args
			gotID := args[len(args)-2]
			gotEpoch := args[len(args)-1]
			if gotID != tc.wantID || gotEpoch != tc.wantEpoch {
				t.Fatalf("verification args = (%#v, %#v), want (%#v, %#v)", gotID, gotEpoch, tc.wantID, tc.wantEpoch)
			}
		})
	}
}
