// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"testing"

	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/policy"
)

func boolPtr(v bool) *bool { return &v }

func TestCollectBroadDeniesSkipsConditionedByFlagOrKeys(t *testing.T) {
	t.Parallel()

	denies := collectBroadDenies([]policy.Statement{
		{Permission: iamv1.Permission{Effect: policy.EffectDeny, HasConditions: boolPtr(true), Actions: []string{"s3:*"}}},
		{Permission: iamv1.Permission{Effect: policy.EffectDeny, HasConditions: boolPtr(false), ConditionKeys: []string{"aws:SourceIp"}, Actions: []string{"s3:*"}}},
		{Permission: iamv1.Permission{Effect: policy.EffectDeny, HasConditions: boolPtr(false), Actions: []string{"ec2:*"}, Resources: []string{"*"}}},
	})
	if len(denies) != 1 || len(denies[0].actions) != 1 || denies[0].actions[0] != "ec2:*" {
		t.Fatalf("collectBroadDenies = %+v, want 1 unconditioned ec2:* deny", denies)
	}
}

func TestExtractBroadEntriesFromAllowConditionedAndWildcardFallbacks(t *testing.T) {
	t.Parallel()

	// 1. ConditionKeys alone (HasConditions=false) marks entry conditioned.
	accKeyOnly := map[broadGrantKey]*broadGrantAccum{}
	extractBroadEntriesFromAllow("uid-p", policy.Statement{
		FactID: "f-cond-key",
		Permission: iamv1.Permission{
			AccountID:     "123456789012",
			Effect:        policy.EffectAllow,
			Actions:       []string{"s3:*"},
			Resources:     []string{"*"},
			HasConditions: boolPtr(false),
			ConditionKeys: []string{"aws:SourceIp"},
		},
	}, nil, accKeyOnly)
	if len(accKeyOnly) != 1 {
		t.Fatalf("accKeyOnly len = %d, want 1", len(accKeyOnly))
	}
	for _, a := range accKeyOnly {
		if !a.allConditioned {
			t.Fatal("entry with ConditionKeys must be marked conditioned")
		}
	}

	// 2. HasConditions=true with no ConditionKeys marks entry conditioned.
	accFlagOnly := map[broadGrantKey]*broadGrantAccum{}
	extractBroadEntriesFromAllow("uid-p", policy.Statement{
		FactID: "f-cond-flag",
		Permission: iamv1.Permission{
			AccountID:     "123456789012",
			Effect:        policy.EffectAllow,
			Actions:       []string{"s3:*"},
			Resources:     []string{"*"},
			HasConditions: boolPtr(true),
		},
	}, nil, accFlagOnly)
	for _, a := range accFlagOnly {
		if !a.allConditioned {
			t.Fatal("entry with HasConditions=true must be marked conditioned")
		}
	}

	// 3. Explicit resource + IsWildcardResource=true keeps explicit resource (does not overwrite with "*").
	accExplicitRes := map[broadGrantKey]*broadGrantAccum{}
	extractBroadEntriesFromAllow("uid-p", policy.Statement{
		FactID: "f-exp-res",
		Permission: iamv1.Permission{
			AccountID:          "123456789012",
			Effect:             policy.EffectAllow,
			Actions:            []string{"s3:*"},
			Resources:          []string{"arn:aws:s3:::specific-bucket/*"},
			IsWildcardResource: boolPtr(true),
		},
	}, nil, accExplicitRes)
	for k := range accExplicitRes {
		if k.resourcePattern != "arn:aws:s3:::specific-bucket/*" {
			t.Fatalf("resourcePattern = %q, want explicit arn:aws:s3:::specific-bucket/*", k.resourcePattern)
		}
	}

	// 4. Empty actions + IsWildcardAction=true falls back to "*"; explicit actions + IsWildcardAction=true keeps explicit action.
	accWildAct := map[broadGrantKey]*broadGrantAccum{}
	extractBroadEntriesFromAllow("uid-p", policy.Statement{
		FactID: "f-wild-act",
		Permission: iamv1.Permission{
			AccountID:          "123456789012",
			Effect:             policy.EffectAllow,
			IsWildcardAction:   boolPtr(true),
			IsWildcardResource: boolPtr(true),
		},
	}, nil, accWildAct)
	if len(accWildAct) != 1 {
		t.Fatalf("accWildAct len = %d, want 1", len(accWildAct))
	}

	accExplicitAct := map[broadGrantKey]*broadGrantAccum{}
	extractBroadEntriesFromAllow("uid-p", policy.Statement{
		FactID: "f-exp-act",
		Permission: iamv1.Permission{
			AccountID:        "123456789012",
			Effect:           policy.EffectAllow,
			Actions:          []string{"s3:*"},
			Resources:        []string{"*"},
			IsWildcardAction: boolPtr(true),
		},
	}, nil, accExplicitAct)
	for k := range accExplicitAct {
		if k.service != "s3" {
			t.Fatalf("explicit s3:* action with IsWildcardAction=true gave service %q, want s3", k.service)
		}
	}
}

func TestDenyMatchesActionAndResourceBoundaries(t *testing.T) {
	t.Parallel()

	// NotAction glob match excludes s3:getobject from the deny, while non-matching iam:createuser is denied.
	notActionDeny := broadDenyRule{notActions: []string{"s3:*"}}
	if denyMatchesAction(notActionDeny, "s3:getobject") {
		t.Fatal("NotAction s3:* must exclude s3:getobject from deny")
	}
	if !denyMatchesAction(notActionDeny, "iam:createuser") {
		t.Fatal("NotAction s3:* must deny iam:createuser")
	}

	// Non-wildcard resource deny matches glob prefix and rejects unrelated resource.
	resDeny := broadDenyRule{resources: []string{"arn:aws:s3:::bucket/*"}}
	if !denyMatchesResource(resDeny, "arn:aws:s3:::bucket/key") {
		t.Fatal("resource deny arn:aws:s3:::bucket/* must match arn:aws:s3:::bucket/key")
	}
	if denyMatchesResource(resDeny, "arn:aws:s3:::other/key") {
		t.Fatal("resource deny arn:aws:s3:::bucket/* must not match arn:aws:s3:::other/key")
	}

	// Wildcard "*" resource and NotResource rules must still match patterns beginning with "*".
	if !denyMatchesResource(broadDenyRule{resources: []string{"*"}}, "*foo") {
		t.Fatal(`wildcard "*" resource deny must match "*foo"`)
	}
	if denyMatchesResource(broadDenyRule{notResources: []string{"*"}}, "*foo") {
		t.Fatal(`wildcard "*" NotResource deny must exclude "*foo"`)
	}
}
