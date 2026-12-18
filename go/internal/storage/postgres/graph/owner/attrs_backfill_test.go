// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

func TestCloudResourceAttributesBackfillerExtractsAllowlistAndStripsSecrets(t *testing.T) {
	t.Parallel()

	lambdaRaw := []byte(`{
		"runtime": "nodejs26.x",
		"package_type": "Zip",
		"vpc_config": {"vpc_id": "vpc-123"},
		"environment": {"SECRET_KEY": "do-not-persist"},
		"tags": {"owner": "team"},
		"role_arn": "arn:aws:iam::123:role/exec"
	}`)
	rdsRaw := []byte(`{
		"engine": "postgres",
		"engine_version": "16.4",
		"multi_az": true,
		"master_password": "secret"
	}`)
	nonAllowlistedOnly := []byte(`{"environment": {"TOKEN": "abc"}, "tags": {"a": "b"}}`)

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{false}}}, // marker probe: incomplete
		{Data: [][]any{
			{"uid-lambda", "aws_lambda_function", "fact-1", lambdaRaw},
			{"uid-rds", "aws_rds_db_instance", "fact-2", rdsRaw},
			{"uid-empty", "aws_lambda_function", "fact-3", nonAllowlistedOnly},
		}},
	}}
	now := time.Date(2026, time.December, 18, 4, 0, 0, 0, time.UTC)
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

	upd := database.Execs[0]
	for _, want := range []string{
		"UPDATE graph_node_owner AS owner",
		"jsonb_build_object('attributes', batch.attrs)",
		"owner.winning_row->>'source_fact_id' = batch.source_fact_id",
		"NOT (owner.winning_row ? 'attributes')",
	} {
		if !strings.Contains(upd.Query, want) {
			t.Fatalf("update SQL missing %q:\n%s", want, upd.Query)
		}
	}
	uids := upd.Args[0].([]string)
	factIDs := upd.Args[1].([]string)
	attrsJSON := upd.Args[2].([]string)
	if !reflect.DeepEqual(uids, []string{"uid-lambda", "uid-rds"}) {
		t.Fatalf("updated uids = %v, want [uid-lambda uid-rds] (uid-empty skipped)", uids)
	}
	if !reflect.DeepEqual(factIDs, []string{"fact-1", "fact-2"}) {
		t.Fatalf("updated factIDs = %v, want [fact-1 fact-2]", factIDs)
	}

	var lambdaGot map[string]any
	if err := json.Unmarshal([]byte(attrsJSON[0]), &lambdaGot); err != nil {
		t.Fatalf("unmarshal lambda attrs: %v", err)
	}
	wantLambda := map[string]any{"runtime": "nodejs26.x", "package_type": "Zip", "vpc_id": "vpc-123"}
	if !reflect.DeepEqual(lambdaGot, wantLambda) {
		t.Fatalf("lambda attrs = %#v, want %#v", lambdaGot, wantLambda)
	}
	if strings.Contains(attrsJSON[0], "SECRET_KEY") || strings.Contains(attrsJSON[0], "tags") || strings.Contains(attrsJSON[0], "role_arn") {
		t.Fatalf("lambda attrs leaked secret/tag/role: %s", attrsJSON[0])
	}

	var rdsGot map[string]any
	if err := json.Unmarshal([]byte(attrsJSON[1]), &rdsGot); err != nil {
		t.Fatalf("unmarshal rds attrs: %v", err)
	}
	wantRDS := map[string]any{"engine": "postgres", "engine_version": "16.4", "multi_az": true}
	if !reflect.DeepEqual(rdsGot, wantRDS) {
		t.Fatalf("rds attrs = %#v, want %#v", rdsGot, wantRDS)
	}

	mark := database.Execs[1]
	if !strings.Contains(mark.Query, "ON CONFLICT (backfill_key) DO NOTHING") {
		t.Fatalf("marker insert is not idempotent:\n%s", mark.Query)
	}
	if got, want := mark.Args[0], ownerstore.CloudResourceAttributesBackfillKey; got != want {
		t.Fatalf("marker key = %v, want %q", got, want)
	}
}

func TestCloudResourceAttributesBackfillerSkipsMarkerWhenAlreadyComplete(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{true}}}, // marker already present
		{Data: nil},             // no missing rows
	}}
	res, err := (ownerstore.CloudResourceAttributesBackfiller{DB: database}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !res.AlreadyComplete || res.Pages != 0 || res.RowsUpdated != 0 {
		t.Fatalf("result = %+v, want AlreadyComplete with 0 pages/updates", res)
	}
	if len(database.Execs) != 0 {
		t.Fatalf("exec count = %d, want 0 when already complete and nothing missing", len(database.Execs))
	}
}

func TestCloudResourceAttributesBackfillCompleteErrorsOnNilQueryer(t *testing.T) {
	t.Parallel()

	if _, err := ownerstore.CloudResourceAttributesBackfillComplete(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil queryer")
	}
	if _, err := (ownerstore.CloudResourceAttributesBackfiller{}).Run(context.Background()); err == nil {
		t.Fatal("expected error for nil DB")
	}
}
