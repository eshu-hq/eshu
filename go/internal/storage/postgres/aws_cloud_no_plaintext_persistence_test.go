// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

func TestAWSLambdaCommitDoesNotPersistPlaintextEnvironmentValues(t *testing.T) {
	t.Parallel()

	const (
		accountID              = "123456789012"
		region                 = "us-east-1"
		serviceKind            = "lambda"
		scopeID                = "aws:123456789012:us-east-1:lambda"
		generationID           = "aws:123456789012:us-east-1:lambda:1"
		redactionPolicyVersion = "aws-launch-2026-05-14"
	)

	observedAt := time.Date(2026, time.May, 14, 12, 30, 0, 0, time.UTC)
	databaseURL := "postgres://user:password@example.internal/app"
	logLevel := "public-looking-but-still-runtime-config"
	key, err := redact.NewKey([]byte("aws-no-plaintext-proof-redaction-key"))
	if err != nil {
		t.Fatalf("NewKey() error = %v, want nil", err)
	}

	redactEnv := func(envKey, raw string) map[string]any {
		redacted := redact.String(raw, "sensitive_env", envKey, key)
		return map[string]any{
			"marker":          redacted.Marker,
			"reason":          redacted.Reason,
			"source":          redacted.Source,
			"ruleset_version": redactionPolicyVersion,
		}
	}

	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:api"
	stableKey := facts.StableID(cloud.AWSResourceFactKind, map[string]any{"account_id": accountID, "region": region, "arn": functionARN})
	envelopes := []facts.Envelope{{
		FactID:           "fact-aws-lambda-redacted-1",
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         cloud.AWSResourceFactKind,
		StableFactKey:    stableKey,
		SchemaVersion:    "1.0.0",
		CollectorKind:    string(scope.CollectorAWS),
		FencingToken:     42,
		ObservedAt:       observedAt,
		SourceConfidence: facts.SourceConfidenceReported,
		SourceRef: facts.Ref{
			SourceSystem:   string(scope.CollectorAWS),
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        stableKey,
			SourceRecordID: functionARN,
		},
		Payload: map[string]any{
			"account_id":    accountID,
			"region":        region,
			"service_kind":  serviceKind,
			"resource_type": "aws_lambda_function",
			"resource_id":   functionARN,
			"arn":           functionARN,
			"name":          "api",
			"attributes": map[string]any{
				"package_type": "Zip",
				"runtime":      "nodejs20.x",
				"environment": map[string]any{
					"DATABASE_URL": redactEnv("DATABASE_URL", databaseURL),
					"LOG_LEVEL":    redactEnv("LOG_LEVEL", logLevel),
				},
			},
		},
	}}

	db := &fakeTransactionalDB{
		tx: &fakeTx{},
		queryResponses: []queueFakeRows{{
			rows: nil,
		}},
	}
	store := NewIngestionStore(db)
	store.Now = func() time.Time { return observedAt }

	scopeValue := scope.IngestionScope{
		ScopeID:       scopeID,
		SourceSystem:  string(scope.CollectorAWS),
		ScopeKind:     scope.KindRegion,
		CollectorKind: scope.CollectorAWS,
		PartitionKey:  scopeID,
		Metadata: map[string]string{
			"account_id":   accountID,
			"region":       region,
			"service_kind": serviceKind,
		},
	}
	generation := scope.ScopeGeneration{
		GenerationID:  generationID,
		ScopeID:       scopeID,
		ObservedAt:    observedAt,
		IngestedAt:    observedAt,
		Status:        scope.GenerationStatusPending,
		TriggerKind:   scope.TriggerKindSnapshot,
		FreshnessHint: generationID,
	}
	if err := store.CommitScopeGeneration(
		context.Background(),
		scopeValue,
		generation,
		testfixtures.FactChannel(envelopes),
	); err != nil {
		t.Fatalf("CommitScopeGeneration() error = %v, want nil", err)
	}
	if !db.tx.committed {
		t.Fatal("transaction committed = false, want true")
	}

	argLists := persistedArgLists(db.tx.execs, db.tx.queries)
	assertExecArgsDoNotContain(t, argLists, []string{
		databaseURL,
		logLevel,
	})
	assertExecArgsContain(t, argLists, redactionPolicyVersion)
}

func assertExecArgsContain(t *testing.T, argLists [][]any, needle string) {
	t.Helper()
	for _, args := range argLists {
		for _, arg := range args {
			text := persistedArgText(arg)
			if strings.Contains(text, needle) {
				return
			}
		}
	}
	t.Fatalf("exec/query args did not contain %q", needle)
}
