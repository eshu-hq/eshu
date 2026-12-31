// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost_test

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	ssmHostLiveScope      = "aws-collector://ssm-host-live"
	ssmHostLiveGeneration = "generation:ssm-host-live"
	ssmHostLiveOldGen     = "generation:ssm-host-live-old"
	ssmHostLiveInstanceA  = "i-0abcdef1234567890"
	ssmHostLiveInstanceB  = "i-0fedcba9876543210"
)

// ssmHostProofAdminEnv resolves the disposable-database admin DSN the same
// way the other disposable_storage group proofs do: ESHU_POSTGRES_DSN first,
// then the supply-chain runtime-index pair the scheduled disposable_storage
// step provides.
func ssmHostProofAdminEnv() (adminDSN, optIn string) {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		return dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")),
		os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE")
}

// openSSMHostProofDB builds a fresh disposable database through the
// production bootstrap and seeds the SSM host scope shape the reader proves.
func openSSMHostEnvelopeProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	adminDSN, optIn := ssmHostProofAdminEnv()
	if adminDSN == "" {
		t.Skip("needs ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")
	}
	// Clones the process template instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, db := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	return ctx, db
}

// TestListSSMHostFactEnvelopesReturnsActiveInstanceRowsLive proves the
// cross-scope SSM host reader against real Postgres: platform and
// application facts for the requested instances come back as envelopes, rows
// for other instances, superseded captures, and tombstones do not, and a
// limit that cuts the set reports truncated.
func TestListSSMHostFactEnvelopesReturnsActiveInstanceRowsLive(t *testing.T) {
	ctx, db := openSSMHostEnvelopeProofDB(t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'aws_cloud', 'collector-aws-cloud', $1, 'collector-aws-cloud',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		ssmHostLiveScope, now,
	); err != nil {
		t.Fatalf("insert AWS scope: %v", err)
	}
	for _, generation := range []struct {
		id     string
		status string
	}{
		{ssmHostLiveGeneration, "active"},
		{ssmHostLiveOldGen, "superseded"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, ssmHostLiveScope, now, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
		ssmHostLiveScope, ssmHostLiveGeneration,
	); err != nil {
		t.Fatalf("point scope at active generation: %v", err)
	}
	seed := []struct {
		factID     string
		generation string
		kind       string
		payload    string
		tombstone  bool
	}{
		{"ssm-fact-platform-a", ssmHostLiveGeneration, "aws_ssm_host_platform", `{"partition":"aws","account_id":"123456789012","region":"us-east-1","instance_id":"` + ssmHostLiveInstanceA + `","resource_type":"AWS::EC2::Instance","source_type":"ssm_inventory","capture_time":"2026-12-07T00:00:00Z","observation_time":"2026-12-07T00:05:00Z"}`, false},
		{"ssm-fact-app-a", ssmHostLiveGeneration, "aws_ssm_host_application", `{"partition":"aws","account_id":"123456789012","region":"us-east-1","instance_id":"` + ssmHostLiveInstanceA + `","resource_type":"AWS::EC2::Instance","source_type":"AWS:Application","schema_version":"1.0.0","capture_time":"2026-12-07T00:00:00Z","name":"Apache Tomcat","version":"8.5.99"}`, false},
		{"ssm-fact-platform-b", ssmHostLiveGeneration, "aws_ssm_host_platform", `{"partition":"aws","account_id":"123456789012","region":"us-east-1","instance_id":"` + ssmHostLiveInstanceB + `","resource_type":"AWS::EC2::Instance","source_type":"ssm_inventory","capture_time":"2026-12-07T00:00:00Z","observation_time":"2026-12-07T00:05:00Z"}`, false},
		{"ssm-fact-platform-a-old", ssmHostLiveOldGen, "aws_ssm_host_platform", `{"partition":"aws","account_id":"123456789012","region":"us-east-1","instance_id":"` + ssmHostLiveInstanceA + `","resource_type":"AWS::EC2::Instance","source_type":"ssm_inventory","capture_time":"2026-12-07T00:00:00Z","observation_time":"2026-12-07T00:05:00Z"}`, false},
		{"ssm-fact-platform-a-tomb", ssmHostLiveGeneration, "aws_ssm_host_platform", `{"partition":"aws","account_id":"123456789012","region":"us-east-1","instance_id":"` + ssmHostLiveInstanceA + `","resource_type":"AWS::EC2::Instance","source_type":"ssm_inventory","capture_time":"2026-12-07T00:00:00Z","observation_time":"2026-12-07T00:05:00Z"}`, true},
	}
	for _, row := range seed {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, fencing_token)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'collector-aws-cloud', $5, $6, $6, $7, $8::jsonb, 0)`,
			row.factID, ssmHostLiveScope, row.generation, row.kind, "key-"+row.factID, now, row.tombstone, row.payload,
		); err != nil {
			t.Fatalf("insert %s: %v", row.factID, err)
		}
	}
	store := factstore.NewFactStore(postgres.SQLDB{DB: db})

	envelopes, skipped, truncated, err := store.ListSSMHostFactEnvelopes(ctx, []string{ssmHostLiveInstanceA}, 100)
	if err != nil {
		t.Fatalf("ListSSMHostFactEnvelopes: %v", err)
	}
	if truncated {
		t.Fatal("truncated = true, want false for a complete read")
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d, want 0", skipped)
	}
	got := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		got = append(got, envelope.FactID)
		if envelope.ScopeID != ssmHostLiveScope || envelope.GenerationID != ssmHostLiveGeneration {
			t.Fatalf("envelope %s carries scope %s generation %s, want the active AWS pair", envelope.FactID, envelope.ScopeID, envelope.GenerationID)
		}
	}
	slices.Sort(got)
	want := []string{"ssm-fact-app-a", "ssm-fact-platform-a"}
	if !slices.Equal(got, want) {
		t.Fatalf("fact IDs = %#v, want %#v (no other-instance, superseded, or tombstoned rows)", got, want)
	}

	// A limit that cuts the set keeps what it read and reports truncated.
	envelopes, _, truncated, err = store.ListSSMHostFactEnvelopes(ctx, []string{ssmHostLiveInstanceA, ssmHostLiveInstanceB}, 2)
	if err != nil {
		t.Fatalf("limited ListSSMHostFactEnvelopes: %v", err)
	}
	if len(envelopes) != 2 {
		t.Fatalf("len(envelopes) = %d, want 2 (the kept page)", len(envelopes))
	}
	if !truncated {
		t.Fatal("truncated = false, want true when the limit cuts the set")
	}

	// An empty key set reads nothing.
	envelopes, skipped, truncated, err = store.ListSSMHostFactEnvelopes(ctx, nil, 100)
	if err != nil {
		t.Fatalf("empty ListSSMHostFactEnvelopes: %v", err)
	}
	if len(envelopes) != 0 || skipped != 0 || truncated {
		t.Fatalf("empty read = (%d, %d, %v), want (0, 0, false)", len(envelopes), skipped, truncated)
	}
}
