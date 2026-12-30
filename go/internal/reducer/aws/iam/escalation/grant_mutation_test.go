// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package escalation

import (
	"testing"

	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/policy"
)

func TestBuildIAMPrincipalGrantDeferredCanAssumeCountsOnlyAssumeRoleOnce(t *testing.T) {
	t.Parallel()

	var nonAssumeTally iamEscalationTally
	buildIAMPrincipalGrant([]policy.Statement{
		{
			FactID: "f-s3",
			Permission: iamv1.Permission{
				Effect:    policy.EffectAllow,
				Actions:   []string{"s3:getobject"},
				Resources: []string{"*"},
			},
		},
	}, &nonAssumeTally)
	if nonAssumeTally.deferredCanAssume != 0 {
		t.Fatalf("non-AssumeRole statement deferredCanAssume = %d, want 0", nonAssumeTally.deferredCanAssume)
	}

	var multiAssumeTally iamEscalationTally
	buildIAMPrincipalGrant([]policy.Statement{
		{
			FactID: "f-assume-1",
			Permission: iamv1.Permission{
				Effect:    policy.EffectAllow,
				Actions:   []string{"sts:assumerole"},
				Resources: []string{"*"},
			},
		},
		{
			FactID: "f-assume-2",
			Permission: iamv1.Permission{
				Effect:    policy.EffectAllow,
				Actions:   []string{"sts:assumerole"},
				Resources: []string{"*"},
			},
		},
	}, &multiAssumeTally)
	if multiAssumeTally.deferredCanAssume != 1 {
		t.Fatalf("two AssumeRole statements deferredCanAssume = %d, want 1", multiAssumeTally.deferredCanAssume)
	}
}
