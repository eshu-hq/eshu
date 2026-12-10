// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestResolveTraceStartAnchorPositiveAllSupportedLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		selector    string
		candidate   deployment.ResolvedImpactAnchor
		wantPattern string
		wantValue   string
	}{
		{
			name:        "cloud_resource_by_arn",
			selector:    "arn:aws:s3:::payments-ledger",
			candidate:   deployment.ResolvedImpactAnchor{ID: "aws:s3:us-east-1:111:payments-ledger", UID: "aws:s3:us-east-1:111:payments-ledger", Name: "payments-ledger", Label: "CloudResource", Labels: []string{"CloudResource"}},
			wantPattern: "(start:CloudResource {uid: $start_id})",
			wantValue:   "aws:s3:us-east-1:111:payments-ledger",
		},
		{
			name:        "container_image_by_digest",
			selector:    "sha256:deadbeef01",
			candidate:   deployment.ResolvedImpactAnchor{ID: "oci:manifest:sha256:deadbeef01", UID: "oci:manifest:sha256:deadbeef01", Name: "sha256:deadbeef01", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
			wantPattern: "(start:ContainerImage {uid: $start_id})",
			wantValue:   "oci:manifest:sha256:deadbeef01",
		},
		{
			name:        "workload_by_unique_name",
			selector:    "payments-api",
			candidate:   deployment.ResolvedImpactAnchor{ID: "workload:payments-api", Name: "payments-api", Label: "Workload", Labels: []string{"Workload"}, RepoID: "repo-payments"},
			wantPattern: "(start:Workload {id: $start_id})",
			wantValue:   "workload:payments-api",
		},
		{
			name:        "terraform_state_resource_by_address",
			selector:    "aws_s3_bucket.ledger",
			candidate:   deployment.ResolvedImpactAnchor{ID: "tsr:ledger", UID: "tsr:uid:ledger", Name: "aws_s3_bucket.ledger", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}},
			wantPattern: "(start:TerraformStateResource {uid: $start_id})",
			wantValue:   "tsr:uid:ledger",
		},
		{
			name:        "dns_record_by_fqdn",
			selector:    "api.payments.example.com",
			candidate:   deployment.ResolvedImpactAnchor{ID: "dns:api", UID: "dns:api", Name: "api.payments.example.com", Label: "DNSRecord", Labels: []string{"DNSRecord"}, RepoID: "repo-iac"},
			wantPattern: "(start:DNSRecord {uid: $start_id})",
			wantValue:   "dns:api",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lookups := 0
			start, ambiguous, err := ResolveTraceStartAnchor(
				context.Background(),
				&fakeReverseGraph{},
				ownership.Checker{},
				querycontract.RepositoryAccessFilter{AllScopes: true},
				tc.selector,
				func(callCtx context.Context) ([]deployment.ResolvedImpactAnchor, error) {
					lookups++
					deadline, ok := callCtx.Deadline()
					if !ok || time.Until(deadline) > TraceAnchorResolveTimeout+time.Second {
						t.Errorf("expected bounded anchor deadline <= %v, got ok=%v until=%v", TraceAnchorResolveTimeout, ok, time.Until(deadline))
					}
					return []deployment.ResolvedImpactAnchor{tc.candidate}, nil
				},
			)
			if err != nil {
				t.Fatalf("ResolveTraceStartAnchor() err = %v", err)
			}
			if len(ambiguous) != 0 {
				t.Fatalf("ambiguous = %#v, want none", ambiguous)
			}
			if start == nil || start.ID != tc.candidate.ID || start.Label != tc.candidate.Label {
				t.Fatalf("start = %+v, want %+v", start, tc.candidate)
			}
			if got := start.Pattern("start", "start_id"); got != tc.wantPattern {
				t.Fatalf("Pattern() = %q, want %q", got, tc.wantPattern)
			}
			if got := start.AnchorValue(); got != tc.wantValue {
				t.Fatalf("AnchorValue() = %q, want %q", got, tc.wantValue)
			}
			if lookups != 1 {
				t.Fatalf("lookups = %d, want 1", lookups)
			}
		})
	}
}

func TestResolveTraceStartAnchorNegativeUnmatchedAndEmptyGrant(t *testing.T) {
	t.Parallel()

	t.Run("unmatched_bare_selector", func(t *testing.T) {
		t.Parallel()
		lookups := 0
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(),
			&fakeReverseGraph{},
			ownership.Checker{},
			querycontract.RepositoryAccessFilter{AllScopes: true},
			"bare-unknown-repo",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				lookups++
				return nil, nil
			},
		)
		if err != nil || start != nil || len(ambiguous) != 0 {
			t.Fatalf("got (%+v, %#v, %v), want (nil, nil, nil)", start, ambiguous, err)
		}
		if lookups != 1 {
			t.Fatalf("lookups = %d, want 1 bounded candidate lookup", lookups)
		}
	})

	t.Run("empty_grant_zero_calls", func(t *testing.T) {
		t.Parallel()
		lookups := 0
		empty := querycontract.RepositoryAccessFilter{}
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(),
			&fakeReverseGraph{},
			ownership.Checker{},
			empty,
			"payments",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				lookups++
				return []deployment.ResolvedImpactAnchor{{ID: "cr:1", Label: "CloudResource"}}, nil
			},
		)
		if err != nil || start != nil || len(ambiguous) != 0 {
			t.Fatalf("got (%+v, %#v, %v), want (nil, nil, nil)", start, ambiguous, err)
		}
		if lookups != 0 {
			t.Fatalf("lookups = %d, want 0 on empty grant", lookups)
		}
	})
}

func TestResolveTraceStartAnchorAmbiguousFailsClosedAcrossLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		selector       string
		candidates     []deployment.ResolvedImpactAnchor
		wantDNSMessage bool
	}{
		{
			name:     "cloud_resources",
			selector: "payments-bucket",
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "cr:1", UID: "cr:1", Name: "payments-bucket", Label: "CloudResource", Labels: []string{"CloudResource"}},
				{ID: "cr:2", UID: "cr:2", Name: "payments-bucket", Label: "CloudResource", Labels: []string{"CloudResource"}},
			},
		},
		{
			name:     "container_images",
			selector: "sha256:shared",
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "img:1", UID: "img:1", Name: "sha256:shared", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
				{ID: "img:2", UID: "img:2", Name: "sha256:shared", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
			},
		},
		{
			name:     "workloads",
			selector: "api",
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "wl:1", Name: "api", Label: "Workload", Labels: []string{"Workload"}, RepoID: "repo-1"},
				{ID: "wl:2", Name: "api", Label: "Workload", Labels: []string{"Workload"}, RepoID: "repo-2"},
			},
		},
		{
			name:     "terraform_state_resources",
			selector: "aws_s3_bucket.logs",
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "tsr:1", UID: "tsr:1", Name: "aws_s3_bucket.logs", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}},
				{ID: "tsr:2", UID: "tsr:2", Name: "aws_s3_bucket.logs", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}},
			},
		},
		{
			name:           "dns_records",
			selector:       "api.example.com",
			wantDNSMessage: true,
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "dns:1", UID: "dns:1", Name: "api.example.com", Label: "DNSRecord", Labels: []string{"DNSRecord"}, RepoID: "repo-iac"},
				{ID: "dns:2", UID: "dns:2", Name: "api.example.com", Label: "DNSRecord", Labels: []string{"DNSRecord"}, RepoID: "repo-iac"},
			},
		},
		{
			name:     "mixed_labels",
			selector: "payments",
			candidates: []deployment.ResolvedImpactAnchor{
				{ID: "cr:payments", UID: "cr:payments", Name: "payments", Label: "CloudResource", Labels: []string{"CloudResource"}},
				{ID: "wl:payments", Name: "payments", Label: "Workload", Labels: []string{"Workload"}, RepoID: "repo-payments"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start, ambiguous, err := ResolveTraceStartAnchor(
				context.Background(),
				&fakeReverseGraph{},
				ownership.Checker{},
				querycontract.RepositoryAccessFilter{AllScopes: true},
				tc.selector,
				func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
					return tc.candidates, nil
				},
			)
			if err != nil {
				t.Fatalf("ResolveTraceStartAnchor() err = %v", err)
			}
			if start != nil {
				t.Fatalf("start = %+v, want nil on ambiguity", start)
			}
			if len(ambiguous) != len(tc.candidates) {
				t.Fatalf("len(ambiguous) = %d, want %d", len(ambiguous), len(tc.candidates))
			}

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v0/impact/trace-resource-to-code", nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			WriteTraceAmbiguousStartError(rec, req, ambiguous)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409", rec.Code)
			}
			var env map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode envelope: %v", err)
			}
			errObj := querycontract.MapValue(env, "error")
			if got := querycontract.StringVal(errObj, "code"); got != string(querycontract.ErrorCodeAmbiguous) {
				t.Fatalf("error.code = %q, want ambiguous", got)
			}
			msg := querycontract.StringVal(errObj, "message")
			if tc.wantDNSMessage && !strings.Contains(msg, "DNS records") {
				t.Fatalf("DNS ambiguous message = %q, want DNS guidance", msg)
			}
			if !tc.wantDNSMessage && !strings.Contains(msg, "canonical UID, ARN, or ID") {
				t.Fatalf("resource ambiguous message = %q, want canonical UID/ARN/ID guidance", msg)
			}
			details := querycontract.MapValue(errObj, "details")
			if cands := querycontract.MapSliceValue(details, "candidates"); len(cands) != len(tc.candidates) {
				t.Fatalf("details.candidates len = %d, want %d", len(cands), len(tc.candidates))
			}
		})
	}
}

func TestResolveTraceStartAnchorScopedFilteringBeforeAmbiguity(t *testing.T) {
	t.Parallel()

	accessA := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repo-a"},
		Allowed:              map[string]struct{}{"repo-a": {}},
	}

	g := &fakeReverseGraph{
		runFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (img:ContainerImage {uid: u})"):
				return []map[string]any{
					{"uid": "img:a1", "repo_id": "repo-a"},
					{"uid": "img:a2", "repo_id": "repo-a"},
					{"uid": "img:foreign", "repo_id": "repo-b"},
				}, nil
			case strings.Contains(cypher, "MATCH (n:CloudResource)<-[:USES]-(wi:WorkloadInstance)"):
				return []map[string]any{
					{"uid": "cr:a1", "repo_id": "repo-a"},
					{"uid": "cr:a2", "repo_id": "repo-a"},
					{"uid": "cr:foreign", "repo_id": "repo-b"},
				}, nil
			case strings.Contains(cypher, "MATCH (n:TerraformStateResource)<-[:MATCHES_STATE]-(t:TerraformResource)"):
				return []map[string]any{
					{"uid": "tsr:a1", "repo_id": "repo-a"},
					{"uid": "tsr:foreign", "repo_id": "repo-b"},
				}, nil
			default:
				return nil, nil
			}
		},
	}
	checker := ownership.Checker{Graph: g, Route: ownership.RouteTraceResourceToCode}

	t.Run("one_granted_plus_one_ungranted_cloud_resource_resolves_without_409", func(t *testing.T) {
		t.Parallel()
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), g, checker, accessA, "shared-bucket",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return []deployment.ResolvedImpactAnchor{
					{ID: "cr:foreign", UID: "cr:foreign", Name: "shared-bucket", Label: "CloudResource", Labels: []string{"CloudResource"}},
					{ID: "cr:a1", UID: "cr:a1", Name: "shared-bucket", Label: "CloudResource", Labels: []string{"CloudResource"}},
				}, nil
			},
		)
		if err != nil || len(ambiguous) != 0 {
			t.Fatalf("got start=%+v ambiguous=%#v err=%v; want single granted cr:a1", start, ambiguous, err)
		}
		if start == nil || start.UID != "cr:a1" {
			t.Fatalf("start = %+v, want cr:a1", start)
		}
	})

	t.Run("one_granted_plus_one_ungranted_container_image_resolves_without_409", func(t *testing.T) {
		t.Parallel()
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), g, checker, accessA, "sha256:dup",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return []deployment.ResolvedImpactAnchor{
					{ID: "img:foreign", UID: "img:foreign", Name: "sha256:dup", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
					{ID: "img:a1", UID: "img:a1", Name: "sha256:dup", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
				}, nil
			},
		)
		if err != nil || len(ambiguous) != 0 {
			t.Fatalf("got start=%+v ambiguous=%#v err=%v; want single granted img:a1", start, ambiguous, err)
		}
		if start == nil || start.UID != "img:a1" {
			t.Fatalf("start = %+v, want img:a1", start)
		}
	})

	t.Run("two_granted_plus_one_ungranted_returns_only_granted_candidates", func(t *testing.T) {
		t.Parallel()
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), g, checker, accessA, "sha256:dup",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return []deployment.ResolvedImpactAnchor{
					{ID: "img:foreign", UID: "img:foreign", Name: "sha256:dup", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
					{ID: "img:a1", UID: "img:a1", Name: "sha256:dup", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
					{ID: "img:a2", UID: "img:a2", Name: "sha256:dup", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
				}, nil
			},
		)
		if err != nil || start != nil {
			t.Fatalf("got start=%+v err=%v, want nil start on 2 granted images", start, err)
		}
		if len(ambiguous) != 2 {
			t.Fatalf("len(ambiguous) = %d, want 2 granted images only: %#v", len(ambiguous), ambiguous)
		}
		for _, cand := range ambiguous {
			if querycontract.StringVal(cand, "uid") == "img:foreign" {
				t.Fatalf("scoped ambiguity leaked ungranted candidate: %#v", ambiguous)
			}
		}
	})

	t.Run("one_granted_plus_one_ungranted_terraform_state_resource_resolves", func(t *testing.T) {
		t.Parallel()
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), g, checker, accessA, "aws_s3_bucket.shared",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return []deployment.ResolvedImpactAnchor{
					{ID: "tsr:foreign", UID: "tsr:foreign", Name: "aws_s3_bucket.shared", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}},
					{ID: "tsr:a1", UID: "tsr:a1", Name: "aws_s3_bucket.shared", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}},
				}, nil
			},
		)
		if err != nil || len(ambiguous) != 0 || start == nil || start.UID != "tsr:a1" {
			t.Fatalf("got start=%+v ambiguous=%#v err=%v, want tsr:a1", start, ambiguous, err)
		}
	})

	t.Run("zero_granted_candidates_renders_as_not_found", func(t *testing.T) {
		t.Parallel()
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), g, checker, accessA, "only-foreign",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return []deployment.ResolvedImpactAnchor{
					{ID: "cr:foreign", UID: "cr:foreign", Name: "only-foreign", Label: "CloudResource", Labels: []string{"CloudResource"}},
					{ID: "img:foreign", UID: "img:foreign", Name: "only-foreign", Label: "ContainerImage", Labels: []string{"ContainerImage"}},
				}, nil
			},
		)
		if err != nil || start != nil || len(ambiguous) != 0 {
			t.Fatalf("got (%+v, %#v, %v), want (nil, nil, nil)", start, ambiguous, err)
		}
	})
}

func TestResolveTraceStartAnchorCapsCandidatesAndWrapsTimeout(t *testing.T) {
	t.Parallel()

	t.Run("caps_ambiguous_candidates_at_limit", func(t *testing.T) {
		t.Parallel()
		many := make([]deployment.ResolvedImpactAnchor, 0, deployment.ImpactAnchorCandidateLimit+10)
		for i := range deployment.ImpactAnchorCandidateLimit + 10 {
			many = append(many, deployment.ResolvedImpactAnchor{
				ID:     fmt.Sprintf("cr:%03d", i),
				UID:    fmt.Sprintf("cr:%03d", i),
				Name:   "shared",
				Label:  "CloudResource",
				Labels: []string{"CloudResource"},
			})
		}
		start, ambiguous, err := ResolveTraceStartAnchor(
			context.Background(), &fakeReverseGraph{}, ownership.Checker{},
			querycontract.RepositoryAccessFilter{AllScopes: true},
			"shared",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) { return many, nil },
		)
		if err != nil || start != nil {
			t.Fatalf("got start=%+v err=%v, want nil start", start, err)
		}
		if len(ambiguous) != deployment.ImpactAnchorCandidateLimit {
			t.Fatalf("len(ambiguous) = %d, want capped %d", len(ambiguous), deployment.ImpactAnchorCandidateLimit)
		}
	})

	t.Run("maps_local_anchor_timeout_to_graph_read_deadline", func(t *testing.T) {
		t.Parallel()
		_, _, err := ResolveTraceStartAnchor(
			context.Background(), &fakeReverseGraph{}, ownership.Checker{},
			querycontract.RepositoryAccessFilter{AllScopes: true},
			"slow-selector",
			func(context.Context) ([]deployment.ResolvedImpactAnchor, error) {
				return nil, context.DeadlineExceeded
			},
		)
		if !errors.Is(err, querycontract.ErrGraphReadDeadline) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want wrapped ErrGraphReadDeadline and context.DeadlineExceeded", err)
		}
	})
}

func TestAttachReverseTraceProvenancePrefersTerraformStateUID(t *testing.T) {
	t.Parallel()
	var seenStateUIDs []string
	g := &fakeReverseGraph{runFn: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
		if raw, ok := params["state_uids"].([]string); ok {
			seenStateUIDs = append([]string(nil), raw...)
		}
		return []map[string]any{{"role": "provisioning", "resolution_path": "matches_state", "repo_id": "repo-iac", "state_uid": "tsr:canonical-uid"}}, nil
	}}
	resp := map[string]any{"paths": []map[string]any{}, "count": 0}
	start := &deployment.ResolvedImpactAnchor{ID: "legacy-tsr-id", UID: "tsr:canonical-uid", Label: "TerraformStateResource", Labels: []string{"TerraformStateResource"}}
	var paths []map[string]any
	if err := AttachReverseTraceProvenance(context.Background(), g, ownership.Checker{}, querycontract.RepositoryAccessFilter{AllScopes: true}, start, 10, resp, &paths); err != nil {
		t.Fatalf("AttachReverseTraceProvenance() err = %v", err)
	}
	if len(seenStateUIDs) != 1 || seenStateUIDs[0] != start.UID {
		t.Fatalf("state_uids = %v, want [%q]", seenStateUIDs, start.UID)
	}
}

func BenchmarkResolveTraceStartAnchorBroadSelector(b *testing.B) {
	candidates := make([]deployment.ResolvedImpactAnchor, 0, deployment.ImpactAnchorCandidateLimit)
	for i := range deployment.ImpactAnchorCandidateLimit {
		id := fmt.Sprintf("aws:ecr:us-east-1:111:repo-%02d", i)
		candidates = append(candidates, deployment.ResolvedImpactAnchor{ID: id, UID: id, Name: "payments", Label: "CloudResource", Labels: []string{"CloudResource"}})
	}
	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	graph := &fakeReverseGraph{}
	checker := ownership.Checker{}
	resolve := func(context.Context) ([]deployment.ResolvedImpactAnchor, error) { return candidates, nil }

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		start, ambiguous, err := ResolveTraceStartAnchor(context.Background(), graph, checker, access, "payments", resolve)
		if err != nil || start != nil || len(ambiguous) != deployment.ImpactAnchorCandidateLimit {
			b.Fatalf("unexpected result: start=%v len(ambiguous)=%d err=%v", start, len(ambiguous), err)
		}
	}
}
