// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3logsto

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type recordingUnifiedLogsToWriter struct {
	writeCalls      int
	writtenRows     []map[string]any
	writeEvidence   string
	retractCalls    int
	retractScopeIDs []string
	retractEvidence string
	writeErr        error
	retractErr      error
}

func (w *recordingUnifiedLogsToWriter) WriteUnifiedLogsToEdges(
	_ context.Context, rows []map[string]any, _, _, evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeEvidence = evidenceSource
	return w.writeErr
}

func (w *recordingUnifiedLogsToWriter) RetractUnifiedLogsToEdges(
	_ context.Context, scopeIDs []string, _, evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopeIDs = append(w.retractScopeIDs, scopeIDs...)
	w.retractEvidence = evidenceSource
	return w.retractErr
}

func unifiedAWSResourceEnv(factID, acct, region, resType, resID, arn, name, state string, attrs map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: cloud.AWSResourceSchemaVersion,
		Payload: map[string]any{
			"account_id":    acct,
			"region":        region,
			"resource_type": resType,
			"resource_id":   resID,
			"arn":           arn,
			"name":          name,
			"state":         state,
			"attributes":    attrs,
		},
	}
}

func findUnifiedEdge(rows []map[string]any, srcUID, dstUID string) (map[string]any, bool) {
	for _, r := range rows {
		if r["source_uid"] == srcUID && r["target_uid"] == dstUID {
			return r, true
		}
	}
	return nil, false
}

func TestUnifiedLogsToMaterializationCoversAllLogSources(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"
	albARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/prod/111"
	nlbARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/net/edge/222"
	wafARN := "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/prod-acl/123"
	trailARN := "arn:aws:cloudtrail:us-east-1:111122223333:trail/org-trail"
	s3LogsARN := "arn:aws:s3:::central-forensic-logs"
	cwLogsARN := "arn:aws:logs:us-east-1:111122223333:log-group:/aws/forensic/prod"

	envelopes := []facts.Envelope{
		// Targets
		unifiedAWSResourceEnv("f-s3-logs", acct, region, "aws_s3_bucket", s3LogsARN, s3LogsARN, "central-forensic-logs", "active", nil),
		unifiedAWSResourceEnv("f-cw-logs", acct, region, "aws_cloudwatch_logs_log_group", cwLogsARN, cwLogsARN, "/aws/forensic/prod", "active", nil),
		// Producers
		unifiedAWSResourceEnv("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, "prod", "active", map[string]any{
			"type": "application", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "central-forensic-logs",
		}),
		unifiedAWSResourceEnv("f-nlb", acct, region, "aws_elbv2_load_balancer", nlbARN, nlbARN, "edge", "active", map[string]any{
			"type": "network", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "central-forensic-logs",
		}),
		unifiedAWSResourceEnv("f-waf", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, "prod-acl", "active", map[string]any{
			"logging_enabled":      true,
			"log_destination_arns": []any{cwLogsARN},
		}),
		unifiedAWSResourceEnv("f-vpc", acct, region, "aws_ec2_vpc", "vpc-1", "", "vpc-1", "available", nil),
		unifiedAWSResourceEnv("f-fl-s3", acct, region, "aws_vpc_flow_log", "fl-1", "", "fl-1", "ACTIVE", map[string]any{
			"resource_id": "vpc-1", "log_destination_type": "s3", "log_destination": s3LogsARN, "flow_log_status": "ACTIVE",
		}),
		unifiedAWSResourceEnv("f-fl-cw", acct, region, "aws_vpc_flow_log", "fl-2", "", "fl-2", "ACTIVE", map[string]any{
			"resource_id": "vpc-1", "log_destination_type": "cloud-watch-logs", "log_group_name": "/aws/forensic/prod", "flow_log_status": "ACTIVE",
		}),
		unifiedAWSResourceEnv("f-trail", acct, region, "aws_cloudtrail_trail", trailARN, trailARN, "org-trail", "active", map[string]any{
			"s3_bucket_name": "central-forensic-logs", "cloudwatch_logs_log_group_arn": cwLogsARN + ":*", "logging_enabled": true,
		}),
		{
			FactID:        "f-cf-logpush",
			FactKind:      factschema.FactKindCloudflareLogpushJob,
			SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id":         acct,
				"job_id":             "lp-1",
				"dataset":            "http_requests",
				"enabled":            true,
				"destination_scheme": "s3",
				"destination_bucket": "central-forensic-logs",
			},
		},
	}

	phase1Writer := &recordingS3LogsToEdgeWriter{}
	unifiedWriter := &recordingUnifiedLogsToWriter{}
	handler := S3LogsToMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: envelopes},
		EdgeWriter:      phase1Writer,
		UnifiedWriter:   unifiedWriter,
		ReadinessLookup: readyLookup(true, true),
	}

	result, err := handler.Handle(context.Background(), s3LogsToIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q", result.Status)
	}
	if unifiedWriter.writeCalls != 1 || unifiedWriter.writeEvidence != unifiedLogsToEvidenceSource {
		t.Fatalf("writeCalls=%d evidence=%q", unifiedWriter.writeCalls, unifiedWriter.writeEvidence)
	}

	s3UID := cloudjoin.CloudResourceUID(acct, region, "aws_s3_bucket", s3LogsARN)
	cwUID := cloudjoin.CloudResourceUID(acct, region, "aws_cloudwatch_logs_log_group", cwLogsARN)

	cases := []struct {
		name              string
		srcUID            string
		dstUID            string
		wantSourceType    string
		wantTargetService string
	}{
		{"alb", cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_load_balancer", albARN), s3UID, "alb_access_logs", "aws_s3_bucket"},
		{"nlb", cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_load_balancer", nlbARN), s3UID, "nlb_access_logs", "aws_s3_bucket"},
		{"waf", cloudjoin.CloudResourceUID(acct, region, "aws_wafv2_web_acl", wafARN), cwUID, "waf_logs", "aws_cloudwatch_log_group"},
		{"vpc_flow_s3", cloudjoin.CloudResourceUID(acct, region, "aws_ec2_vpc", "vpc-1"), s3UID, "vpc_flow_logs", "aws_s3_bucket"},
		{"vpc_flow_cw", cloudjoin.CloudResourceUID(acct, region, "aws_ec2_vpc", "vpc-1"), cwUID, "vpc_flow_logs", "aws_cloudwatch_log_group"},
		{"cloudtrail_s3", cloudjoin.CloudResourceUID(acct, region, "aws_cloudtrail_trail", trailARN), s3UID, "cloudtrail", "aws_s3_bucket"},
		{"cloudtrail_cw", cloudjoin.CloudResourceUID(acct, region, "aws_cloudtrail_trail", trailARN), cwUID, "cloudtrail", "aws_cloudwatch_log_group"},
		{"cloudflare", cloudjoin.CloudResourceUID(acct, "global", "cloudflare_logpush_job", "lp-1"), s3UID, "cloudflare_logpush", "aws_s3_bucket"},
	}

	for _, tc := range cases {
		edge, ok := findUnifiedEdge(unifiedWriter.writtenRows, tc.srcUID, tc.dstUID)
		if !ok {
			t.Fatalf("%s: missing edge %s -> %s in %#v", tc.name, tc.srcUID, tc.dstUID, unifiedWriter.writtenRows)
		}
		if edge["log_source_type"] != tc.wantSourceType || edge["target_service_type"] != tc.wantTargetService {
			t.Fatalf("%s: got (%v, %v), want (%s, %s)", tc.name, edge["log_source_type"], edge["target_service_type"], tc.wantSourceType, tc.wantTargetService)
		}
		if !reflect.DeepEqual(edge["log_source_types"], []string{tc.wantSourceType}) {
			t.Fatalf("%s: log_source_types = %#v", tc.name, edge["log_source_types"])
		}
	}
	if phase1Writer.writeCalls != 0 {
		t.Fatalf("Phase 1 s3-logs-to writeCalls = %d, want 0 when no s3_bucket_posture present", phase1Writer.writeCalls)
	}
}

func TestUnifiedLogsToMaterializationNegativeAmbiguousAndRetract(t *testing.T) {
	t.Parallel()

	const acct1, acct2, region = "111122223333", "444455556666", "us-east-1"

	t.Run("disabled logging and missing destination emit zero edges", func(t *testing.T) {
		albARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/off/111"
		wafARN := "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/missing/123"
		envelopes := []facts.Envelope{
			unifiedAWSResourceEnv("f-s3", acct1, region, "aws_s3_bucket", "arn:aws:s3:::existing", "arn:aws:s3:::existing", "existing", "active", nil),
			unifiedAWSResourceEnv("f-alb-off", acct1, region, "aws_elbv2_load_balancer", albARN, albARN, "off", "active", map[string]any{
				"type": "application", "access_logs_s3_enabled": false, "access_logs_s3_bucket": "existing",
			}),
			unifiedAWSResourceEnv("f-waf-missing", acct1, region, "aws_wafv2_web_acl", wafARN, wafARN, "missing", "active", map[string]any{
				"logging_enabled": true, "log_destination_arns": []any{"arn:aws:s3:::does-not-exist"},
			}),
		}
		unifiedWriter := &recordingUnifiedLogsToWriter{}
		handler := S3LogsToMaterializationHandler{
			FactLoader:      &stubFactLoader{envelopes: envelopes},
			EdgeWriter:      &recordingS3LogsToEdgeWriter{},
			UnifiedWriter:   unifiedWriter,
			ReadinessLookup: readyLookup(true, true),
		}
		if _, err := handler.Handle(context.Background(), s3LogsToIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(unifiedWriter.writtenRows) != 0 {
			t.Fatalf("expected 0 edges, got %#v", unifiedWriter.writtenRows)
		}
	})

	t.Run("ambiguous duplicate bucket name across accounts fails closed", func(t *testing.T) {
		albARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/prod/111"
		envelopes := []facts.Envelope{
			unifiedAWSResourceEnv("f-b1", acct1, region, "aws_s3_bucket", "arn:aws:s3:::dup-logs", "arn:aws:s3:::dup-logs", "dup-logs", "active", nil),
			unifiedAWSResourceEnv("f-b2", acct2, region, "aws_s3_bucket", "arn:aws:s3:::dup-logs", "arn:aws:s3:::dup-logs", "dup-logs", "active", nil),
			unifiedAWSResourceEnv("f-alb", acct1, region, "aws_elbv2_load_balancer", albARN, albARN, "prod", "active", map[string]any{
				"type": "application", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "dup-logs",
			}),
		}
		unifiedWriter := &recordingUnifiedLogsToWriter{}
		handler := S3LogsToMaterializationHandler{
			FactLoader:      &stubFactLoader{envelopes: envelopes},
			EdgeWriter:      &recordingS3LogsToEdgeWriter{},
			UnifiedWriter:   unifiedWriter,
			ReadinessLookup: readyLookup(true, true),
		}
		if _, err := handler.Handle(context.Background(), s3LogsToIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(unifiedWriter.writtenRows) != 0 {
			t.Fatalf("ambiguous bucket across accounts must yield 0 edges, got %#v", unifiedWriter.writtenRows)
		}
	})

	t.Run("prior generation retracts Phase 2 under distinct evidence source", func(t *testing.T) {
		phase1Writer := &recordingS3LogsToEdgeWriter{}
		unifiedWriter := &recordingUnifiedLogsToWriter{}
		handler := S3LogsToMaterializationHandler{
			FactLoader:           &stubFactLoader{},
			EdgeWriter:           phase1Writer,
			UnifiedWriter:        unifiedWriter,
			ReadinessLookup:      readyLookup(true, true),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		}
		if _, err := handler.Handle(context.Background(), s3LogsToIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if unifiedWriter.retractCalls != 1 || unifiedWriter.retractEvidence != unifiedLogsToEvidenceSource {
			t.Fatalf("retractCalls=%d evidence=%q", unifiedWriter.retractCalls, unifiedWriter.retractEvidence)
		}
		if phase1Writer.retractEvidence != s3LogsToEvidenceSource {
			t.Fatalf("Phase 1 retractEvidence = %q, want untouched %q", phase1Writer.retractEvidence, s3LogsToEvidenceSource)
		}
	})

	t.Run("reprojection is idempotent and preserves Phase 1 untouched", func(t *testing.T) {
		s3ARN := "arn:aws:s3:::central-logs"
		albARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/prod/111"
		envelopes := []facts.Envelope{
			unifiedAWSResourceEnv("f-s3", acct1, region, "aws_s3_bucket", s3ARN, s3ARN, "central-logs", "active", nil),
			unifiedAWSResourceEnv("f-alb", acct1, region, "aws_elbv2_load_balancer", albARN, albARN, "prod", "active", map[string]any{
				"type": "application", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "central-logs",
			}),
		}
		first := &recordingUnifiedLogsToWriter{}
		second := &recordingUnifiedLogsToWriter{}
		h1 := S3LogsToMaterializationHandler{FactLoader: &stubFactLoader{envelopes: envelopes}, EdgeWriter: &recordingS3LogsToEdgeWriter{}, UnifiedWriter: first, ReadinessLookup: readyLookup(true, true)}
		h2 := S3LogsToMaterializationHandler{FactLoader: &stubFactLoader{envelopes: envelopes}, EdgeWriter: &recordingS3LogsToEdgeWriter{}, UnifiedWriter: second, ReadinessLookup: readyLookup(true, true)}
		if _, err := h1.Handle(context.Background(), s3LogsToIntent()); err != nil {
			t.Fatalf("first Handle() error = %v", err)
		}
		if _, err := h2.Handle(context.Background(), s3LogsToIntent()); err != nil {
			t.Fatalf("second Handle() error = %v", err)
		}
		if len(first.writtenRows) != 1 || !reflect.DeepEqual(first.writtenRows, second.writtenRows) {
			t.Fatalf("expected deterministic rows across reruns: first=%#v second=%#v", first.writtenRows, second.writtenRows)
		}
	})
}
