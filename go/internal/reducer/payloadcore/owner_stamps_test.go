// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestStampOwnerLivenessWritesWinningEnvelopeVerdicts pins the stamp values
// against the envelope, including the direction-1 AppSync case (payload
// data_type names the key while resource_type does not) and whitespace
// trimming of the scope and generation keys.
func TestStampOwnerLivenessWritesWinningEnvelopeVerdicts(t *testing.T) {
	t.Parallel()

	row := map[string]any{OwnerGenerationIDField: "stale"}
	StampOwnerLiveness(row, facts.Envelope{
		ScopeID:      " aws-scope ",
		GenerationID: " gen-9 ",
		IsTombstone:  true,
		Payload: map[string]any{
			"resource_type": "aws_appsync_graphql_api",
			"data_type":     "aws_appsync_api_key",
		},
	})
	if got := row[OwnerScopeIDField]; got != "aws-scope" {
		t.Fatalf("scope stamp = %#v, want aws-scope", got)
	}
	if got := row[OwnerGenerationIDField]; got != "gen-9" {
		t.Fatalf("generation stamp = %#v, want gen-9", got)
	}
	if got := row[OwnerSourceIsTombstoneField]; got != true {
		t.Fatalf("tombstone stamp = %#v, want true", got)
	}
	if got := row[OwnerSourcePayloadAppSyncKeyField]; got != true {
		t.Fatalf("appsync stamp = %#v, want true", got)
	}
}

// TestPayloadNamesAppSyncAPIKey covers the payload predicate's two fields and
// the negative space: an unrelated payload, an empty payload, and a payload
// whose type merely contains the literal as a substring.
func TestPayloadNamesAppSyncAPIKey(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{name: "resource_type names key", payload: map[string]any{"resource_type": "aws_appsync_api_key"}, want: true},
		{name: "data_type names key", payload: map[string]any{"data_type": "aws_appsync_api_key"}, want: true},
		{name: "graphql api is not a key", payload: map[string]any{"resource_type": "aws_appsync_graphql_api"}, want: false},
		{name: "substring does not match", payload: map[string]any{"resource_type": "x_aws_appsync_api_key"}, want: false},
		// The legacy summary SQL compares payload->>'resource_type' with
		// exact equality, and the backfill stamp SQL does the same, so a
		// whitespace-padded value names no key on any of the three sides.
		{name: "padded resource_type does not match", payload: map[string]any{"resource_type": " aws_appsync_api_key "}, want: false},
		{name: "padded data_type does not match", payload: map[string]any{"data_type": "\taws_appsync_api_key"}, want: false},
		{name: "non-string value does not match", payload: map[string]any{"resource_type": 42}, want: false},
		{name: "empty payload", payload: nil, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := PayloadNamesAppSyncAPIKey(tc.payload); got != tc.want {
				t.Fatalf("PayloadNamesAppSyncAPIKey(%v) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestStampOwnerAttributesPersistsAllowlistAndStripsSecrets(t *testing.T) {
	t.Parallel()

	row := map[string]any{"uid": "u1"}
	StampOwnerAttributes(row, "aws_lambda_function", map[string]any{
		"runtime":      "nodejs26.x",
		"package_type": "Zip",
		"vpc_config":   map[string]any{"vpc_id": "vpc-1"},
		"environment":  map[string]any{"DB_PASSWORD": "secret"},
		"tags":         map[string]any{"team": "core"},
		"role_arn":     "arn:aws:iam::123:role/lambda",
	})
	want := map[string]any{
		"runtime":      "nodejs26.x",
		"package_type": "Zip",
		"vpc_id":       "vpc-1",
	}
	if !reflect.DeepEqual(row[OwnerAttributesField], want) {
		t.Fatalf("row[attributes] = %#v, want %#v", row[OwnerAttributesField], want)
	}

	// Non-allowlisted resource type deletes any stale attributes key.
	StampOwnerAttributes(row, "aws_iam_role", map[string]any{"runtime": "nodejs26.x"})
	if _, exists := row[OwnerAttributesField]; exists {
		t.Fatalf("expected attributes key to be removed for non-allowlisted type, got %#v", row[OwnerAttributesField])
	}

	// Nil row is a safe no-op.
	StampOwnerAttributes(nil, "aws_lambda_function", map[string]any{"runtime": "nodejs26.x"})

	// map[string]string inputs convert non-empty maps and clear stale attributes on empty maps.
	StampOwnerAttributes(row, "aws_lambda_function", map[string]string{
		"runtime": "python3.12",
		"tags":    "must-not-persist",
	})
	if !reflect.DeepEqual(row[OwnerAttributesField], map[string]any{"runtime": "python3.12"}) {
		t.Fatalf("row[attributes] from map[string]string = %#v, want runtime=python3.12", row[OwnerAttributesField])
	}
	StampOwnerAttributes(row, "aws_lambda_function", map[string]string{})
	if _, exists := row[OwnerAttributesField]; exists {
		t.Fatalf("expected empty map[string]string to delete attributes, got %#v", row[OwnerAttributesField])
	}
}

func TestStampOwnerAttributesFromPayloadHandlesPresentAndEmptyPayloads(t *testing.T) {
	t.Parallel()

	row := map[string]any{"uid": "u1"}
	StampOwnerAttributesFromPayload(row, "aws_lambda_function", map[string]any{
		"attributes": map[string]any{
			"runtime":     "nodejs26.x",
			"environment": map[string]any{"SECRET": "drop"},
		},
	})
	if !reflect.DeepEqual(row[OwnerAttributesField], map[string]any{"runtime": "nodejs26.x"}) {
		t.Fatalf("row[attributes] = %#v, want runtime=nodejs26.x", row[OwnerAttributesField])
	}

	// Empty or nil payload clears stale attributes.
	StampOwnerAttributesFromPayload(row, "aws_lambda_function", nil)
	if _, exists := row[OwnerAttributesField]; exists {
		t.Fatalf("expected nil payload to delete attributes, got %#v", row[OwnerAttributesField])
	}
	row[OwnerAttributesField] = map[string]any{"runtime": "stale"}
	StampOwnerAttributesFromPayload(row, "aws_lambda_function", map[string]any{})
	if _, exists := row[OwnerAttributesField]; exists {
		t.Fatalf("expected empty payload to delete attributes, got %#v", row[OwnerAttributesField])
	}
}
