// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"reflect"
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestDecidePostureCutsNamesOnlyTheInspector2Service pins that a cut posture
// read is an Inspector2 cut, named by the canonical source_service the posture
// rows carry. The carry reads rows whose source_service equals the cut's
// service exactly, so a legacy or mixed-case Inspector token must become
// inspector2, and a cut naming another finding service carries nothing.
func TestDecidePostureCutsNamesOnlyTheInspector2Service(t *testing.T) {
	t.Parallel()
	for _, service := range []string{"inspector2", "inspector", "Inspector2", " INSPECTOR "} {
		t.Run("cut "+service, func(t *testing.T) {
			t.Parallel()
			got := DecidePostureCuts(testScopeID, []facts.Envelope{postureWarning(t, service, postureRegion, awsv1.ErrorClassNetworkTimeout)}, nil)
			want := []Slice{{ServiceKind: "inspector2", Region: postureRegion, ErrorClass: awsv1.ErrorClassNetworkTimeout}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("DecidePostureCuts(%q) = %+v, want %+v", service, got, want)
			}
		})
	}
	for _, service := range []string{"guardduty", "securityhub", "ec2"} {
		t.Run("no cut "+service, func(t *testing.T) {
			t.Parallel()
			if got := DecidePostureCuts(testScopeID, []facts.Envelope{postureWarning(t, service, postureRegion, awsv1.ErrorClassNetworkTimeout)}, nil); len(got) != 0 {
				t.Fatalf("DecidePostureCuts(%q) = %+v, want none", service, got)
			}
		})
	}
}

// TestDecidePostureCutsLeavesTheCutToAnyInspector2Slice pins that a failed
// whole-service slice supersedes the cut whatever spelling of Inspector2 it
// names, as it does for the canonical one: the slice already carries posture
// rows, so a second read for the cut would be wasted.
func TestDecidePostureCutsLeavesTheCutToAnyInspector2Slice(t *testing.T) {
	t.Parallel()
	for _, service := range []string{"inspector2", "inspector", "Inspector2", " INSPECTOR "} {
		t.Run(service, func(t *testing.T) {
			t.Parallel()
			failed := []Slice{{ServiceKind: service, Region: postureRegion, ErrorClass: awsv1.ErrorClassThrottled}}
			own := []facts.Envelope{postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)}
			if got := DecidePostureCuts(testScopeID, own, failed); len(got) != 0 {
				t.Fatalf("DecidePostureCuts() with a failed %q slice = %+v, want none", service, got)
			}
		})
	}
}
