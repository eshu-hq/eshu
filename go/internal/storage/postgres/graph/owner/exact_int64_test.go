// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceAttributesBackfillerExactInt64Ballast proves a winning
// row whose attributes sub-object carries a >2^53 integer still backfills
// its allowlisted string attributes. The allowlist copies only string and
// bool attributes, so no numeric value is observable past the decode; the
// pin is that the fact_records sub-object now goes through the exact
// decoder without skipping the candidate.
func TestCloudResourceAttributesBackfillerExactInt64Ballast(t *testing.T) {
	t.Parallel()

	lambdaRaw := []byte(`{
		"runtime": "nodejs26.x",
		"package_type": "Zip",
		"exact_count": 9007199254740993
	}`)
	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}}, // marker probe: incomplete
		{Data: [][]any{
			{"uid-lambda", "aws_lambda_function", "fact-1", lambdaRaw},
		}},
	}}
	now := time.Date(2026, time.December, 23, 0, 0, 0, 0, time.UTC)
	backfiller := ownerstore.CloudResourceAttributesBackfiller{
		DB:  database,
		Now: func() time.Time { return now },
	}
	res, err := backfiller.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.AlreadyComplete || res.Pages != 1 {
		t.Fatalf("result = %+v, want 1 fresh page", res)
	}
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d (update + marker)", got, want)
	}
	attrsJSON := database.Execs[0].Args[2].([]string)
	if len(attrsJSON) != 1 {
		t.Fatalf("updated attrs = %v, want the lambda row only", attrsJSON)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(attrsJSON[0]), &got); err != nil {
		t.Fatalf("unmarshal lambda attrs: %v", err)
	}
	want := map[string]any{"runtime": "nodejs26.x", "package_type": "Zip"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lambda attrs = %#v, want %#v", got, want)
	}
}
