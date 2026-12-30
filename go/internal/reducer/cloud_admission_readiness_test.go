// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
)

// TestClassifyCloudRetractErrorMarksUndrainedAdmissionRetryable pins the
// readiness classification of a fence refusal: the sentinel (wrapped with
// scope detail, as storage returns it) becomes a Retryable error in the
// cloud_admission_not_ready class that still unwraps to the sentinel, while
// an unrelated retract error passes through untouched and unclassified.
func TestClassifyCloudRetractErrorMarksUndrainedAdmissionRetryable(t *testing.T) {
	t.Parallel()

	cause := fmt.Errorf("%w: scope-b/gen-2=pending", reducercontract.ErrCloudAdmissionUndrained)
	got := cloud.ClassifyCloudRetractError(fmt.Errorf("retract dead cloud resource nodes: %w", cause))
	if !errors.Is(got, reducercontract.ErrCloudAdmissionUndrained) {
		t.Fatalf("classified error %v does not unwrap to the sentinel", got)
	}
	if !IsRetryable(got) {
		t.Fatalf("classified error %v is not Retryable", got)
	}
	var classed interface{ FailureClass() string }
	if !errors.As(got, &classed) || classed.FailureClass() != cloud.CloudAdmissionNotReadyFailureClass {
		t.Fatalf("classified error %v does not report %q", got, cloud.CloudAdmissionNotReadyFailureClass)
	}

	other := errors.New("graph delete failed")
	if got := cloud.ClassifyCloudRetractError(other); got != other {
		t.Fatalf("unrelated error was rewritten: %v", got)
	}
	if cloud.ClassifyCloudRetractError(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}

type stubScopedRetractFactLoader struct {
	envelopes []facts.Envelope
}

func (l stubScopedRetractFactLoader) ListFacts(
	context.Context, string, string,
) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

type providerScopedTestRetracter struct {
	pendingScopes map[string][]string // provider -> pending scope IDs
	deleted       []string
}

func (r *providerScopedTestRetracter) RetractDeadCloudResourceNodes(
	ctx context.Context,
	uids []string,
	evidenceSource string,
) (int, error) {
	return r.RetractDeadCloudResourceNodesForScope(ctx, "", uids, evidenceSource)
}

func (r *providerScopedTestRetracter) RetractDeadCloudResourceNodesForScope(
	_ context.Context,
	scopeID string,
	uids []string,
	evidenceSource string,
) (int, error) {
	provider, scopePrefix := reducercontract.CloudAdmissionFenceScope(evidenceSource, scopeID)
	for pendingProvider, scopes := range r.pendingScopes {
		if provider != "" && pendingProvider != provider {
			continue
		}
		for _, pendingScope := range scopes {
			if scopePrefix != "" && pendingScope != scopePrefix && !hasScopePrefix(pendingScope, scopePrefix) {
				continue
			}
			return 0, fmt.Errorf("%w: %s/gen-pending=pending", reducercontract.ErrCloudAdmissionUndrained, pendingScope)
		}
	}
	r.deleted = append(r.deleted, uids...)
	return len(uids), nil
}

func hasScopePrefix(scopeID, prefix string) bool {
	return len(scopeID) > len(prefix) && scopeID[:len(prefix)] == prefix && scopeID[len(prefix)] == ':'
}

// TestCloudAdmissionFenceScopeAndRetractFlow pins provider and account scoping
// across factload.RetractDeadCloudResourceNodes: Cloudflare materialization
// completes retraction while unrelated AWS cloud_inventory_admission
// generations are pending, and still defers with CloudAdmissionNotReadyFailureClass
// when an active Cloudflare admission in the same account is undrained.
func TestCloudAdmissionFenceScopeAndRetractFlow(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		evidenceSource string
		scopeID        string
		wantProvider   string
		wantPrefix     string
	}{
		{"cloudflare_account", "reducer/cloudflare-resource", "cloudflare:acct-1:global", "cloudflare", "cloudflare:acct-1"},
		{"aws_account", "reducer/aws-resources", "aws:111122223333:us-east-1:ecr", "aws", "aws:111122223333"},
		{"gcp_project", "reducer/gcp-resources", "gcp:project:demo-proj:compute:us", "gcp", "gcp:project:demo-proj"},
		{"azure_subscription", "reducer/azure-resources", "azure:tenant-demo:subscription:sub-1:all:all:resource_graph", "azure", "azure:tenant-demo:subscription:sub-1"},
		{"azure_noncanonical_provider_only", "reducer/azure-resources", "azure:subscription:sub-1:eastus", "azure", ""},
		{"synthetic_scope_provider_only", "reducer/aws-resources", "scope-a", "aws", ""},
		{"unknown_fails_closed", "reducer/unknown", "custom-scope", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider, prefix := reducercontract.CloudAdmissionFenceScope(tc.evidenceSource, tc.scopeID)
			if provider != tc.wantProvider || prefix != tc.wantPrefix {
				t.Fatalf("CloudAdmissionFenceScope(%q, %q) = (%q, %q), want (%q, %q)",
					tc.evidenceSource, tc.scopeID, provider, prefix, tc.wantProvider, tc.wantPrefix)
			}
		})
	}

	priorGen := func(context.Context, string, string) (string, bool, error) { return "gen-cf-1", true, nil }
	priorUIDs := func([]facts.Envelope) (map[string]struct{}, error) {
		return map[string]struct{}{"cloud_resource:cf-dead": {}, "cloud_resource:cf-keep": {}}, nil
	}
	currentUIDs := map[string]struct{}{"cloud_resource:cf-keep": {}}

	// Positive: unrelated AWS pending admissions do not block Cloudflare retract.
	retractUnblocked := &providerScopedTestRetracter{
		pendingScopes: map[string][]string{
			"aws": {"aws:111122223333:us-east-1:ecr", "aws:222233334444:us-east-1:core"},
		},
	}
	n, err := load.RetractDeadCloudResourceNodes(
		context.Background(),
		stubScopedRetractFactLoader{},
		priorGen,
		retractUnblocked,
		"cloudflare:acct-1:global",
		"gen-cf-2",
		[]string{"cloudflare_zone"},
		priorUIDs,
		currentUIDs,
		"reducer/cloudflare-resource",
	)
	if err != nil {
		t.Fatalf("RetractDeadCloudResourceNodes(cloudflare with pending AWS) error = %v, want nil", err)
	}
	if n != 1 || !slices.Equal(retractUnblocked.deleted, []string{"cloud_resource:cf-dead"}) {
		t.Fatalf("retracted=%d deleted=%v, want 1 and [cloud_resource:cf-dead]", n, retractUnblocked.deleted)
	}

	// Negative: active Cloudflare admission in the same account still defers cleanly.
	retractBlocked := &providerScopedTestRetracter{
		pendingScopes: map[string][]string{
			"cloudflare": {"cloudflare:acct-1:global:sibling"},
		},
	}
	n, err = load.RetractDeadCloudResourceNodes(
		context.Background(),
		stubScopedRetractFactLoader{},
		priorGen,
		retractBlocked,
		"cloudflare:acct-1:global",
		"gen-cf-2",
		[]string{"cloudflare_zone"},
		priorUIDs,
		currentUIDs,
		"reducer/cloudflare-resource",
	)
	if n != 0 || !errors.Is(err, reducercontract.ErrCloudAdmissionUndrained) {
		t.Fatalf("RetractDeadCloudResourceNodes(cloudflare pending) = (%d, %v), want (0, ErrCloudAdmissionUndrained)", n, err)
	}
	if !IsRetryable(err) {
		t.Fatalf("classified cloudflare deferral %v must be retryable", err)
	}
	var classed interface{ FailureClass() string }
	if !errors.As(err, &classed) || classed.FailureClass() != cloud.CloudAdmissionNotReadyFailureClass {
		t.Fatalf("classified cloudflare deferral %v does not report %q", err, cloud.CloudAdmissionNotReadyFailureClass)
	}
}
