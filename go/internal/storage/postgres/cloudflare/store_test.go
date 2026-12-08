// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingQueryer struct {
	queries []string
	args    [][]any
	step    int
	stepRow []db.Rows
	rows    db.Rows
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	idx := q.step
	q.step++
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	if idx < len(q.stepRow) && q.stepRow[idx] != nil {
		return q.stepRow[idx], nil
	}
	if q.rows != nil {
		return q.rows, nil
	}
	return &stubRows{}, nil
}

type stubRows struct {
	data [][]any
	idx  int
}

func (r *stubRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *[]byte:
			*d = row[i].([]byte)
		case *time.Time:
			*d = row[i].(time.Time)
		default:
			return errors.New("unsupported stub scan destination")
		}
	}
	return nil
}

func (r *stubRows) Err() error   { return nil }
func (r *stubRows) Close() error { return nil }

func TestOriginCandidateStoreRequiresDatabase(t *testing.T) {
	t.Parallel()

	var nilStore *OriginCandidateStore
	if _, err := nilStore.LoadOriginCandidates(context.Background()); err == nil {
		t.Fatal("nil OriginCandidateStore must error")
	}

	emptyStore := &OriginCandidateStore{}
	if _, err := emptyStore.LoadOriginCandidates(context.Background()); err == nil {
		t.Fatal("OriginCandidateStore with nil DB must error")
	}
}

func TestOriginCandidateStoreLoadsActiveOriginAndSecurityCandidates(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	q := &recordingQueryer{
		stepRow: []db.Rows{
			&stubRows{
				data: [][]any{
					{
						"fact-alb-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_load_balancer","arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","resource_id":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","attributes":{"dns_name":"app.us-east-1.elb.amazonaws.com","security_groups":["sg-web-1"]}}`),
						observed,
					},
					{
						"fact-gcp-1",
						"gcp:demo-project:global:compute",
						"gen-gcp-1",
						"gcp_cloud_resource",
						[]byte(`{"asset_type":"compute.googleapis.com/ForwardingRule"}`),
						observed.Add(time.Minute),
					},
				},
			},
			&stubRows{
				data: [][]any{
					{
						"fact-listener-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_listener","arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","resource_id":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","attributes":{"load_balancer_arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/1","port":443}}`),
						observed,
					},
					{
						"fact-sgr-1",
						"aws:111122223333:us-east-1:ec2",
						"gen-ec2-1",
						"aws_security_group_rule",
						[]byte(`{"group_id":"sg-web-1","direction":"ingress","source_kind":"cidr_ipv4","source_value":"0.0.0.0/0","is_internet":true}`),
						observed,
					},
				},
			},
			&stubRows{
				data: [][]any{
					{
						"fact-rule-1",
						"aws:111122223333:us-east-1:elbv2",
						"gen-aws-1",
						"aws_resource",
						[]byte(`{"resource_type":"aws_elbv2_rule","attributes":{"listener_arn":"arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/1/443","priority":"1"}}`),
						observed,
					},
				},
			},
		},
	}

	store := NewOriginCandidateStore(q)
	result, err := store.LoadOriginCandidates(context.Background())
	if err != nil {
		t.Fatalf("LoadOriginCandidates() error = %v", err)
	}
	if result.Truncated {
		t.Fatal("unexpected Truncated=true on small result")
	}
	candidates := result.Facts
	if len(candidates) != 5 {
		t.Fatalf("len(candidates) = %d, want 5", len(candidates))
	}
	if candidates[0].FactID != "fact-alb-1" || candidates[0].FactKind != "aws_resource" {
		t.Fatalf("unexpected first candidate: %+v", candidates[0])
	}
	if candidates[1].FactID != "fact-gcp-1" || candidates[1].FactKind != "gcp_cloud_resource" {
		t.Fatalf("unexpected second candidate: %+v", candidates[1])
	}

	if len(q.queries) != 3 {
		t.Fatalf("executed %d queries, want 3 (step 1 endpoints + step 2a listeners/SGs + step 2b rules)", len(q.queries))
	}
	sqlText := q.queries[0]
	for _, wantClause := range []string{
		"s.status = 'active'",
		"g.status = 'active'",
		"fr.is_tombstone = FALSE",
		"fr.fact_kind = 'aws_resource'",
		"fr.fact_kind = 'gcp_cloud_resource'",
		"graph_projection_phase_state",
		"aws_resource_materialization:",
		"gcp_resource_materialization:",
		"canonical_nodes_committed",
		"LIMIT $3",
	} {
		if !strings.Contains(sqlText, wantClause) {
			t.Fatalf("step 1 query missing clause %q:\n%s", wantClause, sqlText)
		}
	}

	args := q.args[0]
	if len(args) != 3 {
		t.Fatalf("len(args) = %d, want 3", len(args))
	}
	awsTypes := args[0].(array.StringArray)
	if !containsString(awsTypes, "aws_elbv2_load_balancer") || !containsString(awsTypes, "aws_elb_load_balancer") || !containsString(awsTypes, "aws_cloudfront_distribution") || containsString(awsTypes, "aws_elbv2_rule") {
		t.Fatalf("step 1 aws endpoint resource types = %v, want only LB/CloudFront endpoint types", awsTypes)
	}
	gcpTypes := args[1].(array.StringArray)
	if !containsString(gcpTypes, "compute.googleapis.com/ForwardingRule") || !containsString(gcpTypes, "compute.googleapis.com/GlobalForwardingRule") || containsString(gcpTypes, "compute.googleapis.com/BackendService") {
		t.Fatalf("step 1 gcp asset types = %v, want bounded ForwardingRule/GlobalForwardingRule types", gcpTypes)
	}
	if gotLimit := args[2].(int); gotLimit != DefaultMaxOriginCandidateRows+1 {
		t.Fatalf("step 1 limit arg = %d, want %d (limit+1 truncation probe)", gotLimit, DefaultMaxOriginCandidateRows+1)
	}

	step2aSQL := q.queries[1]
	for _, wantClause := range []string{
		"aws_elbv2_listener",
		"fr.fact_kind = 'aws_security_group_rule'",
		"direction",
		"ingress",
		"aws_ec2_security_group_rule",
		"LOWER(COALESCE(fr.payload->'attributes'->>'is_egress', '')) <> 'true'",
		"LOWER(COALESCE(fr.payload->'attributes'->'attributes'->>'is_egress', '')) <> 'true'",
		"graph_projection_phase_state",
		"canonical_nodes_committed",
		"LIMIT $3",
	} {
		if !strings.Contains(step2aSQL, wantClause) {
			t.Fatalf("step 2a query missing clause %q:\n%s", wantClause, step2aSQL)
		}
	}
	if strings.Contains(step2aSQL, "::boolean") {
		t.Fatalf("step 2a query must avoid unsafe ::boolean cast on malformed is_egress text:\n%s", step2aSQL)
	}
	step2bSQL := q.queries[2]
	for _, wantClause := range []string{
		"aws_elbv2_rule",
		"graph_projection_phase_state",
		"canonical_nodes_committed",
		"LIMIT $2",
	} {
		if !strings.Contains(step2bSQL, wantClause) {
			t.Fatalf("step 2b query missing clause %q:\n%s", wantClause, step2bSQL)
		}
	}
}

func TestOriginCandidateStoreMarksTruncatedOnLimitOverflow(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	t.Run("step1_candidates_truncated", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{
					data: [][]any{
						{"f1", "aws:1:us-east-1:cloudfront", "g1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
						{"f2", "aws:1:us-east-1:cloudfront", "g1", "aws_resource", []byte(`{"resource_type":"aws_cloudfront_distribution"}`), observed},
					},
				},
			},
		}
		store := NewOriginCandidateStore(q)
		store.MaxRows = 1
		res, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("LoadOriginCandidates() error = %v", err)
		}
		if !res.Truncated || !res.CandidatesTruncated || res.SecurityEvidenceTruncated {
			t.Fatalf("got Truncated=%v CandidatesTruncated=%v SecurityEvidenceTruncated=%v, want true/true/false",
				res.Truncated, res.CandidatesTruncated, res.SecurityEvidenceTruncated)
		}
		if len(res.Facts) != 1 {
			t.Fatalf("len(res.Facts) = %d, want capped at 1", len(res.Facts))
		}
	})

	t.Run("step2_security_evidence_truncated", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{
			stepRow: []db.Rows{
				&stubRows{
					data: [][]any{
						{"f-alb", "aws:1:us-east-1:elbv2", "g1", "aws_resource", []byte(`{"resource_type":"aws_elbv2_load_balancer","arn":"arn:aws:elasticloadbalancing:us-east-1:1:loadbalancer/app/a/1","attributes":{"security_groups":["sg-1"]}}`), observed},
					},
				},
				&stubRows{
					data: [][]any{
						{"f-sg1", "aws:1:us-east-1:ec2", "g1", "aws_security_group_rule", []byte(`{"group_id":"sg-1"}`), observed},
						{"f-sg2", "aws:1:us-east-1:ec2", "g1", "aws_security_group_rule", []byte(`{"group_id":"sg-1"}`), observed},
					},
				},
			},
		}
		store := NewOriginCandidateStore(q)
		store.MaxRows = 1
		res, err := store.LoadOriginCandidates(context.Background())
		if err != nil {
			t.Fatalf("LoadOriginCandidates() error = %v", err)
		}
		if !res.Truncated || res.CandidatesTruncated || !res.SecurityEvidenceTruncated {
			t.Fatalf("got Truncated=%v CandidatesTruncated=%v SecurityEvidenceTruncated=%v, want true/false/true",
				res.Truncated, res.CandidatesTruncated, res.SecurityEvidenceTruncated)
		}
	})
}

func TestOriginCandidateStorePropagatesQueryErrors(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("boom")
	store := NewOriginCandidateStore(&recordingQueryer{err: wantErr})
	_, err := store.LoadOriginCandidates(context.Background())
	if !errors.Is(err, wantErr) {
		t.Fatalf("LoadOriginCandidates() err = %v, want wrapped %v", err, wantErr)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
