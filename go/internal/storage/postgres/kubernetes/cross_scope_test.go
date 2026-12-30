// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingQueryer struct {
	queries []string
	args    [][]any
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	return &fakeRows{}, nil
}

func TestLookupAWSResourcesBindsCleanKeysAndTypes(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	store := NewCrossScopeStore(q)
	if _, err := store.LookupAWSResources(t.Context(), []string{" i-2", "i-1", "i-2", ""}, []string{"aws_ec2_instance"}); err != nil {
		t.Fatalf("LookupAWSResources() error = %v", err)
	}
	if len(q.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(q.queries))
	}
	if got := []string(q.args[0][0].(array.StringArray)); !slices.Equal(got, []string{"i-1", "i-2"}) {
		t.Errorf("keys = %v, want trimmed, deduped, sorted [i-1 i-2]", got)
	}
	for _, fragment := range []string{
		"fact.fact_kind = 'aws_resource'",
		"eshu_aws_resource_target_keys_v1(fact.payload) && $1::text[]",
		"s.active_generation_id = fact.generation_id",
		"g.status = 'active'",
		"fact.is_tombstone = FALSE",
	} {
		if !strings.Contains(q.queries[0], fragment) {
			t.Errorf("aws lookup SQL lacks %q", fragment)
		}
	}
}

func TestLookupsSkipTheQueryWithoutKeys(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	store := NewCrossScopeStore(q)
	if got, err := store.LookupAWSResources(t.Context(), nil, []string{"aws_ec2_instance"}); err != nil || got != nil {
		t.Fatalf("empty aws lookup = %v, %v", got, err)
	}
	if got, err := store.LookupDNSRecords(t.Context(), []string{" "}, nil, []string{"A"}); err != nil || got != nil {
		t.Fatalf("empty dns lookup = %v, %v", got, err)
	}
	if got, err := store.LookupGitOpsApplications(t.Context(), []string{"", "   "}); err != nil || got != nil {
		t.Fatalf("empty gitops lookup = %v, %v", got, err)
	}
	if got, err := store.LookupGitOpsApplicationsByDestinationServers(t.Context(), []string{"", "  ", "/"}); err != nil || got != nil {
		t.Fatalf("empty gitops server lookup = %v, %v", got, err)
	}
	if len(q.queries) != 0 {
		t.Fatalf("queries = %d, want none", len(q.queries))
	}
}

func TestLookupsWrapQueryErrors(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection reset")
	store := NewCrossScopeStore(&recordingQueryer{err: cause})
	if _, err := store.LookupAWSResources(t.Context(), []string{"i-1"}, []string{"aws_ec2_instance"}); !errors.Is(err, cause) {
		t.Errorf("aws lookup error = %v, want wrapped cause", err)
	}
	if _, err := store.LookupDNSRecords(t.Context(), []string{"a.example.com"}, nil, []string{"A"}); !errors.Is(err, cause) {
		t.Errorf("dns lookup error = %v, want wrapped cause", err)
	}
	if _, err := store.LookupGitOpsApplications(t.Context(), []string{"payments"}); !errors.Is(err, cause) {
		t.Errorf("gitops lookup error = %v, want wrapped cause", err)
	}
	if _, err := store.LookupGitOpsApplicationsByDestinationServers(t.Context(), []string{"https://eks.example.com"}); !errors.Is(err, cause) {
		t.Errorf("gitops server lookup error = %v, want wrapped cause", err)
	}
	if _, err := NewCrossScopeStore(nil).LookupAWSResources(t.Context(), []string{"i-1"}, []string{"t"}); err == nil {
		t.Error("nil database error = nil, want rejection")
	}
	if _, err := NewCrossScopeStore(nil).LookupGitOpsApplications(t.Context(), []string{"payments"}); err == nil {
		t.Error("nil database gitops error = nil, want rejection")
	}
	if _, err := NewCrossScopeStore(nil).LookupGitOpsApplicationsByDestinationServers(t.Context(), []string{"https://eks.example.com"}); err == nil {
		t.Error("nil database gitops server error = nil, want rejection")
	}
}

func TestLookupGitOpsApplicationsBindsCleanNamesAndActiveGenerationJoin(t *testing.T) {
	t.Parallel()
	q := &lbQueryer{rows: &lbRows{payloads: []string{
		`{"object_id":"app-1","cluster_id":"hub","namespace":"argocd","name":"payments","group_version_resource":"argoproj.io/v1alpha1/applications"}`,
	}}}
	got, err := NewCrossScopeStore(q).LookupGitOpsApplications(t.Context(), []string{" web ", "payments", "payments", ""})
	if err != nil {
		t.Fatalf("LookupGitOpsApplications() error = %v", err)
	}
	if bound := []string(q.args[0].(array.StringArray)); !slices.Equal(bound, []string{"payments", "web"}) {
		t.Errorf("bound names = %v, want [payments web]", bound)
	}
	if len(got) != 1 || got[0].FactID != "f-0" {
		t.Fatalf("gitops apps = %v, want one scanned envelope f-0", got)
	}
	for _, fragment := range []string{
		"FROM ingestion_scopes AS s",
		"fact.domain_family = 'kubernetes_runtime'",
		"fact.fact_kind = 'kubernetes_live.gitops_application'",
		"fact.is_tombstone = FALSE",
		"s.status = 'active'",
		"g.status = 'active'",
		"fact.generation_id = s.active_generation_id",
		"COALESCE(fact.payload->>'name', '') = ANY($1::text[])",
		"ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC",
	} {
		if !strings.Contains(q.query, fragment) {
			t.Errorf("gitops lookup SQL lacks %q:\n%s", fragment, q.query)
		}
	}
}

func TestLookupGitOpsApplicationsByDestinationServersBindsNormalizedServers(t *testing.T) {
	t.Parallel()
	q := &lbQueryer{rows: &lbRows{payloads: []string{
		`{"object_id":"app-1","cluster_id":"hub","namespace":"argocd","name":"api-svc","destination_server":"https://11111.eks.example.com","destination_name":"spoke-a-dev"}`,
	}}}
	got, err := NewCrossScopeStore(q).LookupGitOpsApplicationsByDestinationServers(t.Context(), []string{
		" HTTPS://11111.EKS.EXAMPLE.COM/ ",
		"https://11111.eks.example.com",
		"https://22222.eks.example.com///",
		"",
	})
	if err != nil {
		t.Fatalf("LookupGitOpsApplicationsByDestinationServers() error = %v", err)
	}
	wantServers := []string{"https://11111.eks.example.com", "https://22222.eks.example.com"}
	if bound := []string(q.args[0].(array.StringArray)); !slices.Equal(bound, wantServers) {
		t.Errorf("bound servers = %v, want %v", bound, wantServers)
	}
	if len(got) != 1 || got[0].FactID != "f-0" {
		t.Fatalf("gitops apps = %v, want one scanned envelope f-0", got)
	}
	for _, fragment := range []string{
		"fact.domain_family = 'kubernetes_runtime'",
		"fact.fact_kind = 'kubernetes_live.gitops_application'",
		"rtrim(lower(btrim(COALESCE(fact.payload->>'destination_server', ''))), '/') = ANY($1::text[])",
		"btrim(COALESCE(fact.payload->>'destination_cluster_id', '')) <> ''",
		"btrim(COALESCE(fact.payload->>'destination_name', '')) <> ''",
	} {
		if !strings.Contains(q.query, fragment) {
			t.Errorf("gitops server lookup SQL lacks %q:\n%s", fragment, q.query)
		}
	}
}

func TestLookupDNSRecordsBindsNamesAliasesAndTypes(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	if _, err := NewCrossScopeStore(q).LookupDNSRecords(t.Context(),
		[]string{"api.example.com"}, []string{"k8s-lb.elb.amazonaws.com"}, []string{"CNAME", "A"}); err != nil {
		t.Fatalf("LookupDNSRecords() error = %v", err)
	}
	if got := []string(q.args[0][2].(array.StringArray)); !slices.Equal(got, []string{"A", "CNAME"}) {
		t.Errorf("record types = %v", got)
	}
	if strings.Contains(q.queries[0], "r.targets &&") || strings.Contains(q.queries[0], "ANY(r.targets") {
		t.Error("dns lookup must not search targets[]; only indexed name and alias predicates")
	}
}

func TestNormalizeHostnameMatchesTheDNSStoreNormalizer(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{" API.Example.COM. ", "a.b", "", "x.", "*.Wild.example.com"} {
		if got, want := NormalizeHostname(raw), clouddns.NormalizeDNSName(raw); got != want {
			t.Errorf("NormalizeHostname(%q) = %q, clouddns.NormalizeDNSName = %q", raw, got, want)
		}
	}
}

// lbRows serves aws_resource rows in the ScanFactEnvelope column order.
type lbRows struct {
	payloads []string
	idx      int
}

func (r *lbRows) Next() bool { r.idx++; return r.idx <= len(r.payloads) }

func (r *lbRows) Scan(dest ...any) error {
	i := r.idx - 1
	values := []any{
		fmt.Sprintf("f-%d", i), "aws:111111111111:us-east-1", "g1", "aws_resource", fmt.Sprintf("k-%d", i),
		"1.0.0", "aws", int64(1), "observed", "aws", fmt.Sprintf("k-%d", i), "", "",
		time.Unix(0, 0).UTC(), false, []byte(r.payloads[i]),
	}
	if len(dest) != len(values) {
		return fmt.Errorf("scan %d destinations, want %d", len(dest), len(values))
	}
	for j, value := range values {
		reflect.ValueOf(dest[j]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}
func (r *lbRows) Err() error   { return nil }
func (r *lbRows) Close() error { return nil }

type lbQueryer struct {
	rows  *lbRows
	query string
	args  []any
}

func (q *lbQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.query, q.args = query, args
	return q.rows, nil
}

// TestLookupAWSLoadBalancersFoldsCaseDualstackAndTrailingDot is the #12231
// regression: the ELB scanners keep the AWS DNSName's case, and Kubernetes
// reports a lowercase host, often with dualstack. and a trailing dot. The
// store binds the folded host, and its Go check, not the SQL pre-filter, is
// the authority over each returned row.
func TestLookupAWSLoadBalancersFoldsCaseDualstackAndTrailingDot(t *testing.T) {
	t.Parallel()
	q := &lbQueryer{rows: &lbRows{payloads: []string{
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:alb","correlation_anchors":["arn:alb","MyApp-ALB","MyApp-ALB-12345.us-east-1.elb.amazonaws.com"]}`,
		// A row the SQL pre-filter let through that does not match in Go.
		`{"account_id":"111111111111","region":"us-east-1","resource_type":"aws_elbv2_load_balancer","resource_id":"arn:other","correlation_anchors":["arn:other","Other-ALB-9.us-east-1.elb.amazonaws.com"]}`,
	}}}
	got, err := NewCrossScopeStore(q).LookupAWSLoadBalancers(t.Context(),
		[]string{"dualstack.myapp-alb-12345.us-east-1.elb.amazonaws.com.", " MYAPP-ALB-12345.us-east-1.elb.amazonaws.com ", ""})
	if err != nil {
		t.Fatalf("LookupAWSLoadBalancers() error = %v", err)
	}
	if q.query != activeAWSLoadBalancersByHostSQL {
		t.Fatalf("query is not the shipped load balancer lookup")
	}
	if bound := []string(q.args[0].(array.StringArray)); !slices.Equal(bound, []string{"myapp-alb-12345.us-east-1.elb.amazonaws.com"}) {
		t.Errorf("bound hosts = %v, want the one folded host", bound)
	}
	if len(got) != 1 || got[0].FactID != "f-0" {
		t.Fatalf("load balancers = %v, want only the mixed-case ALB f-0", got)
	}
	for _, fragment := range []string{
		"fact.domain_family = 'cloud_infra'",
		"fact.fact_kind = 'aws_resource'", "fact.is_tombstone = FALSE",
		"g.status = 'active'", "s.status = 'active'", "fact.generation_id = s.active_generation_id",
		"IN ('aws_elbv2_load_balancer', 'aws_elb_load_balancer')", "lower(",
	} {
		if !strings.Contains(q.query, fragment) {
			t.Errorf("load balancer lookup SQL lacks %q", fragment)
		}
	}
}

func TestLookupAWSLoadBalancersSkipsTheQueryWithoutHosts(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	if got, err := NewCrossScopeStore(q).LookupAWSLoadBalancers(t.Context(), []string{" ", "."}); err != nil || got != nil || len(q.queries) != 0 {
		t.Fatalf("empty lookup = %v, %v, queries %d; want no query", got, err, len(q.queries))
	}
	cause := errors.New("connection reset")
	if _, err := NewCrossScopeStore(&recordingQueryer{err: cause}).LookupAWSLoadBalancers(t.Context(), []string{"a.elb.amazonaws.com"}); !errors.Is(err, cause) {
		t.Errorf("error = %v, want wrapped cause", err)
	}
}

func TestNormalizeLoadBalancerHost(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"dualstack.MyApp-ALB-1.us-east-1.elb.amazonaws.com.": "myapp-alb-1.us-east-1.elb.amazonaws.com",
		" k8s-a.elb.amazonaws.com ":                          "k8s-a.elb.amazonaws.com",
		"DUALSTACK.x.":                                       "x",
		"":                                                   "",
	} {
		if got := NormalizeLoadBalancerHost(raw); got != want {
			t.Errorf("NormalizeLoadBalancerHost(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestLookupAWSResourcesByARNBindsCleanARNsAndProbesTargetKeysIndex(t *testing.T) {
	t.Parallel()
	q := &recordingQueryer{}
	store := NewCrossScopeStore(q)
	arns := []string{
		" arn:aws:rds:us-east-1:111111111111:db:b ",
		"arn:aws:rds:us-east-1:111111111111:db:a",
		"arn:aws:rds:us-east-1:111111111111:db:b",
		"",
	}
	if _, err := store.LookupAWSResourcesByARN(t.Context(), arns); err != nil {
		t.Fatalf("LookupAWSResourcesByARN() error = %v", err)
	}
	if len(q.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(q.queries))
	}
	wantARNs := []string{
		"arn:aws:rds:us-east-1:111111111111:db:a",
		"arn:aws:rds:us-east-1:111111111111:db:b",
	}
	if got := []string(q.args[0][0].(array.StringArray)); !slices.Equal(got, wantARNs) {
		t.Errorf("bound arns = %v, want %v", got, wantARNs)
	}
	for _, fragment := range []string{
		"fact.domain_family = 'cloud_infra'",
		"fact.fact_kind = 'aws_resource'",
		"fact.is_tombstone = FALSE",
		"eshu_aws_resource_target_keys_v1(fact.payload) && $1::text[]",
		"COALESCE(fact.payload->>'arn', '') = ANY($1::text[])",
		"s.status = 'active'",
		"s.active_generation_id = fact.generation_id",
		"g.status = 'active'",
	} {
		if !strings.Contains(q.queries[0], fragment) {
			t.Errorf("aws ARN lookup SQL lacks %q:\n%s", fragment, q.queries[0])
		}
	}

	// Empty ARN set skips the query.
	qEmpty := &recordingQueryer{}
	if got, err := NewCrossScopeStore(qEmpty).LookupAWSResourcesByARN(t.Context(), []string{"", "   "}); err != nil || got != nil || len(qEmpty.queries) != 0 {
		t.Fatalf("empty ARN lookup = %v, %v, queries=%d; want nil, nil, 0", got, err, len(qEmpty.queries))
	}

	// Error wrapping and nil DB rejection.
	cause := errors.New("connection reset")
	if _, err := NewCrossScopeStore(&recordingQueryer{err: cause}).LookupAWSResourcesByARN(t.Context(), wantARNs); !errors.Is(err, cause) {
		t.Errorf("error = %v, want wrapped cause", err)
	}
	if _, err := NewCrossScopeStore(nil).LookupAWSResourcesByARN(t.Context(), wantARNs); err == nil {
		t.Error("nil database ARN lookup error = nil, want rejection")
	}
}
