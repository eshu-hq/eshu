// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// accountResources returns the aws_resource payloads whose resource_type is
// aws_account.
func accountResources(envelopes []facts.Envelope) []map[string]any {
	var out []map[string]any
	for _, envelope := range envelopes {
		if envelope.FactKind != cloud.AWSResourceFactKind {
			continue
		}
		if envelope.Payload["resource_type"] == catalog.ResourceTypeAWSAccount {
			out = append(out, envelope.Payload)
		}
	}
	return out
}

func warningPayloads(envelopes []facts.Envelope) []map[string]any {
	var out []map[string]any
	for _, envelope := range envelopes {
		if envelope.FactKind == cloud.AWSWarningFactKind {
			out = append(out, envelope.Payload)
		}
	}
	return out
}

func TestScannerEmitsAWSAccountForIAMAccountAlias(t *testing.T) {
	envelopes, err := (Scanner{Client: fakeClient{accountAliases: []string{"acme-prod"}}}).Scan(
		context.Background(), testBoundary(),
	)
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	accounts := accountResources(envelopes)
	if len(accounts) != 1 {
		t.Fatalf("aws_account resources = %d, want 1: %#v", len(accounts), accounts)
	}
	got := accounts[0]
	wantARN := "arn:aws:iam::123456789012:root"
	for key, want := range map[string]string{
		"arn":           wantARN,
		"resource_id":   wantARN,
		"resource_type": "aws_account",
		"name":          "acme-prod",
		"account_id":    "123456789012",
		"service_kind":  catalog.ServiceIAM,
	} {
		if got[key] != want {
			t.Fatalf("payload[%q] = %#v, want %q", key, got[key], want)
		}
	}
	attributes, _ := got["attributes"].(map[string]any)
	if attributes["account_alias"] != "acme-prod" {
		t.Fatalf("attributes.account_alias = %#v, want acme-prod", attributes["account_alias"])
	}
	if len(warningPayloads(envelopes)) != 0 {
		t.Fatalf("unexpected warnings: %#v", warningPayloads(envelopes))
	}
}

func TestScannerUsesFirstNonBlankAccountAlias(t *testing.T) {
	envelopes, err := (Scanner{Client: fakeClient{accountAliases: []string{"  ", " acme-prod ", "acme-dr"}}}).Scan(
		context.Background(), testBoundary(),
	)
	if err != nil {
		t.Fatalf("Scan returned error: %v", err)
	}
	accounts := accountResources(envelopes)
	if len(accounts) != 1 || accounts[0]["name"] != "acme-prod" {
		t.Fatalf("aws_account resources = %#v, want one named acme-prod", accounts)
	}
}

func TestScannerAccountAliasPartitionDerivation(t *testing.T) {
	tests := []struct {
		name    string
		region  string
		client  fakeClient
		wantARN string
	}{
		{
			name:   "GovCloud role ARN with global region",
			region: "global",
			client: fakeClient{
				accountAliases: []string{"acme-gov"},
				roles:          []Role{{ARN: "arn:aws-us-gov:iam::123456789012:role/app", Name: "app"}},
			},
			wantARN: "arn:aws-us-gov:iam::123456789012:root",
		},
		{
			name:   "China user ARN with global region",
			region: "global",
			client: fakeClient{
				accountAliases: []string{"acme-cn"},
				users:          []User{{ARN: "arn:aws-cn:iam::123456789012:user/ops", Name: "ops"}},
			},
			wantARN: "arn:aws-cn:iam::123456789012:root",
		},
		{
			name:   "GovCloud boundary region with no resources",
			region: "us-gov-west-1",
			client: fakeClient{
				accountAliases: []string{"acme-gov"},
			},
			wantARN: "arn:aws-us-gov:iam::123456789012:root",
		},
		{
			name:   "China boundary region with no resources",
			region: "cn-north-1",
			client: fakeClient{
				accountAliases: []string{"acme-cn"},
			},
			wantARN: "arn:aws-cn:iam::123456789012:root",
		},
		{
			name:   "commercial default",
			region: "global",
			client: fakeClient{
				accountAliases: []string{"acme-prod"},
			},
			wantARN: "arn:aws:iam::123456789012:root",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			boundary := testBoundary()
			boundary.Region = tt.region
			envelopes, err := (Scanner{Client: tt.client}).Scan(context.Background(), boundary)
			if err != nil {
				t.Fatalf("Scan returned error: %v", err)
			}
			accounts := accountResources(envelopes)
			if len(accounts) != 1 {
				t.Fatalf("aws_account resources = %d, want 1", len(accounts))
			}
			if accounts[0]["arn"] != tt.wantARN || accounts[0]["resource_id"] != tt.wantARN {
				t.Fatalf("arn/resource_id = %v/%v, want %s", accounts[0]["arn"], accounts[0]["resource_id"], tt.wantARN)
			}
		})
	}
}

func TestScannerEmitsNoAccountForBlankAliases(t *testing.T) {
	for name, aliases := range map[string][]string{
		"nil":             nil,
		"empty":           {},
		"whitespace only": {"", "   ", "\t"},
	} {
		t.Run(name, func(t *testing.T) {
			envelopes, err := (Scanner{Client: fakeClient{accountAliases: aliases}}).Scan(
				context.Background(), testBoundary(),
			)
			if err != nil {
				t.Fatalf("Scan returned error: %v", err)
			}
			if got := accountResources(envelopes); len(got) != 0 {
				t.Fatalf("aws_account resources = %#v, want none", got)
			}
			if got := warningPayloads(envelopes); len(got) != 0 {
				t.Fatalf("warnings = %#v, want none", got)
			}
		})
	}
}

func TestScannerSoftSkipsAccountAliasAccessDenied(t *testing.T) {
	for _, code := range []string{"AccessDenied", "AccessDeniedException"} {
		t.Run(code, func(t *testing.T) {
			denied := fmt.Errorf("operation error IAM: ListAccountAliases: %w", &smithy.GenericAPIError{
				Code:    code,
				Message: "not authorized",
			})
			client := fakeClient{
				accountAliasesErr: denied,
				roles:             []Role{{ARN: "arn:aws:iam::123456789012:role/app", Name: "app"}},
			}
			envelopes, err := (Scanner{Client: client}).Scan(context.Background(), testBoundary())
			if err != nil {
				t.Fatalf("Scan returned error for %s: %v", code, err)
			}
			if got := accountResources(envelopes); len(got) != 0 {
				t.Fatalf("aws_account resources = %#v, want none", got)
			}
			counts := factKindCounts(envelopes)
			if counts[cloud.AWSResourceFactKind] != 1 {
				t.Fatalf("aws_resource count = %d, want 1 (the role)", counts[cloud.AWSResourceFactKind])
			}
			warnings := warningPayloads(envelopes)
			if len(warnings) != 1 {
				t.Fatalf("aws_warning count = %d, want 1", len(warnings))
			}
			if warnings[0]["warning_kind"] != "iam_account_alias_access_denied" {
				t.Fatalf("warning_kind = %v", warnings[0]["warning_kind"])
			}
			if warnings[0]["error_class"] != "access_denied" {
				t.Fatalf("error_class = %v", warnings[0]["error_class"])
			}
		})
	}
}

func TestScannerPropagatesOtherAccountAliasErrors(t *testing.T) {
	_, err := (Scanner{Client: fakeClient{accountAliasesErr: errBoom{}}}).Scan(context.Background(), testBoundary())
	if err == nil {
		t.Fatal("Scan returned nil error, want account alias error")
	}
	if !errors.Is(err, errBoom{}) {
		t.Fatalf("error %v does not wrap errBoom", err)
	}

	throttled := &smithy.GenericAPIError{Code: "Throttling", Message: "slow down"}
	_, err = (Scanner{Client: fakeClient{accountAliasesErr: throttled}}).Scan(context.Background(), testBoundary())
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "Throttling" {
		t.Fatalf("error %v must keep the typed smithy.APIError for retry classification", err)
	}
}
