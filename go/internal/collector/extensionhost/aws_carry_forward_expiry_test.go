// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
)

// expiredGuardDutySource is the guardduty source of guardDutySource aged past
// the default carry bound.
func expiredGuardDutySource() awscarry.Source {
	source := guardDutySource()
	stale := testObservedAt().Add(-awscarry.DefaultMaxAge - time.Hour)
	for i := range source.Facts {
		source.Facts[i].ObservedAt = stale
	}
	return source
}

// TestSourceAWSCarryForwardLeavesExpiredSliceUncarried is proof P6: a slice
// older than the carry bound adds no envelope to the claim, arms no carry
// verification writer, and the claim still commits with its own facts and
// whatever the commit policy armed, so the predecessor's rows retract.
func TestSourceAWSCarryForwardLeavesExpiredSliceUncarried(t *testing.T) {
	t.Parallel()
	var ran []string
	_, grants := awsCarryManifest(awsCarryKinds...)
	policy := carryTestPolicy{writer: func(context.Context, collector.CommitExecutor) error {
		ran = append(ran, "policy")
		return nil
	}}
	source, _ := newAWSCarrySource(t, &carryTestStore{source: expiredGuardDutySource(), ran: &ran}, grants, grants, policy)

	collected, ok, err := source.NextClaimed(context.Background(), awsCarryItem())
	if err != nil || !ok {
		t.Fatalf("NextClaimed() = ok %v err %v, want a committed claim", ok, err)
	}
	keys := map[string]bool{}
	for _, envelope := range collectFacts(t, collected) {
		keys[envelope.FactKind+"/"+envelope.StableFactKey] = true
	}
	want := map[string]bool{"aws_warning/warn:guardduty:us-east-1": true, "aws_resource/bucket-1": true}
	if len(keys) != len(want) {
		t.Fatalf("claim envelopes = %v, want exactly the claim's own facts %v", keys, want)
	}
	for key := range want {
		if !keys[key] {
			t.Fatalf("claim envelopes = %v, missing own fact %s", keys, key)
		}
	}
	if collected.StateWriter == nil {
		t.Fatal("StateWriter = nil, want the commit policy's writer to stay armed")
	}
	if err := collected.StateWriter(context.Background(), nil); err != nil {
		t.Fatalf("StateWriter() error = %v", err)
	}
	if len(ran) != 1 || ran[0] != "policy" {
		t.Fatalf("writers ran %v, want only [policy]; the carry verification must not arm", ran)
	}
}

// TestSourceAWSCarryForwardExpiredSliceArmsNoWriterWithoutPolicy proves the
// no-policy case: nothing carried leaves the collected generation with no
// state writer at all.
func TestSourceAWSCarryForwardExpiredSliceArmsNoWriterWithoutPolicy(t *testing.T) {
	t.Parallel()
	var ran []string
	_, grants := awsCarryManifest(awsCarryKinds...)
	source, _ := newAWSCarrySource(t, &carryTestStore{source: expiredGuardDutySource(), ran: &ran}, grants, grants, nil)

	collected, ok, err := source.NextClaimed(context.Background(), awsCarryItem())
	if err != nil || !ok {
		t.Fatalf("NextClaimed() = ok %v err %v, want a committed claim", ok, err)
	}
	if collected.StateWriter != nil {
		t.Fatal("StateWriter armed for a claim that carried nothing")
	}
}
