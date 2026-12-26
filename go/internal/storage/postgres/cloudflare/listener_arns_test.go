// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// Only decodable aws_elbv2_listener resources name the listeners whose rules
// the store loads next. A load balancer or target group decoded from the same
// step must not leak its ARN into the listener-rule query, and malformed
// aws_resource JSON fails closed with a wrapped decode error.
func TestExtractMatchedListenerARNsKeepsOnlyListeners(t *testing.T) {
	t.Parallel()

	facts := []OriginCandidateFact{
		{FactKind: "aws_resource", Payload: `{"resource_type":"aws_elbv2_listener","arn":"arn:listener/b","resource_id":"listener-b"}`},
		{FactKind: "aws_resource", Payload: `{"resource_type":"aws_elbv2_load_balancer","arn":"arn:loadbalancer/a","resource_id":"lb-a"}`},
		{FactKind: "aws_resource", Payload: `{"resource_type":"aws_elbv2_target_group","arn":"arn:targetgroup/c"}`},
		{FactKind: "aws_security_group_rule", Payload: `{"resource_type":"aws_elbv2_listener","arn":"arn:listener/wrong-kind"}`},
		{FactKind: "aws_resource", Payload: `{"resource_type":"aws_elbv2_listener","arn":" arn:listener/a ","resource_id":"listener-b"}`},
	}

	got, err := extractMatchedListenerARNs(facts)
	if err != nil {
		t.Fatalf("extractMatchedListenerARNs() error = %v", err)
	}
	want := []string{"arn:listener/a", "arn:listener/b", "listener-b"}
	if !slices.Equal(got, want) {
		t.Fatalf("extractMatchedListenerARNs() = %q, want %q", got, want)
	}

	_, err = extractMatchedListenerARNs([]OriginCandidateFact{
		{FactID: "fact-bad", FactKind: "aws_resource", Payload: `not json`},
	})
	if err == nil {
		t.Fatal("extractMatchedListenerARNs(not json) error = nil, want wrapped JSON syntax error")
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("extractMatchedListenerARNs(not json) error = %v, want *json.SyntaxError", err)
	}
}
