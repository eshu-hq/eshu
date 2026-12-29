// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"errors"
	"testing"

	cloudjoin "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestAWSCloudStoresSatisfyLayer0Ports(t *testing.T) {
	t.Parallel()

	var _ cloudjoin.SiblingTargetLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.SiblingScopeLister = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.GlobalExposureTargetLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.CloudflareWAFLoader[facts.Envelope] = (*RelationshipTargetStore)(nil)
	var _ cloudjoin.ECSTfstateLookup = ECSTfstateStore{}
}

// TestGlobalExposureTargetFactQueryPreservesErrorChain proves the aws-global
// indirect exposure target fact query wraps its driver cause: callers (and
// the mutation gate's %w -> %v mutant) must observe the sentinel through
// errors.Is, not merely a message mentioning the query.
func TestGlobalExposureTargetFactQueryPreservesErrorChain(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("global exposure fact query boom")
	stub := &globalExposureQueryStub{
		queryerStub: queryerStub{
			scopeRows: [][]any{
				{"aws:123456789012:aws-global:cloudfront", "gen-cf-1", true, true, false},
			},
		},
		globalFactErr: sentinel,
	}
	_, err := (&RelationshipTargetStore{DB: stub}).LoadGlobalExposureTargets(
		context.Background(), "123456789012", "",
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadGlobalExposureTargets() error = %v, want it to wrap the fact query cause", err)
	}
}

// TestCloudflareWAFRulesetFactQueryPreservesErrorChain proves the
// cloudflare_waf_ruleset fact query wraps its driver cause for the same
// contract reason as the aws-global leg above.
func TestCloudflareWAFRulesetFactQueryPreservesErrorChain(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("cloudflare waf ruleset query boom")
	stub := &globalExposureQueryStub{
		cfScopeRows: [][]any{{"cloudflare:cf-acc-1", "gen-1"}},
		cfWAFErr:    sentinel,
	}
	_, err := (&RelationshipTargetStore{DB: stub}).LoadCloudflareWAFRulesets(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadCloudflareWAFRulesets() error = %v, want it to wrap the ruleset query cause", err)
	}
}
