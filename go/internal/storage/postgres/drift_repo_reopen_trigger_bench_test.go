// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// BenchmarkTriggerConfigStateDriftForRepositoryUnchangedAndNonTF is a
// unit-level fake-DB microbenchmark measuring Go-side fingerprint gating and
// zero-scan allocation overhead (not live PostgreSQL latency; see
// drift_repo_reopen_trigger_perf_live_helpers_test.go for live Postgres p50/p95 proofs).
func BenchmarkTriggerConfigStateDriftForRepositoryUnchangedAndNonTF(b *testing.B) {
	now := time.Date(2026, time.December, 6, 17, 0, 0, 0, time.UTC)

	b.Run("non_tf_skip", func(b *testing.B) {
		db := newRepoDriftFakeDB()
		repoScope := "repo:github.com/example/docs"
		db.scopeKinds[repoScope] = string(scope.KindRepository)
		db.activeGen[repoScope] = "gen-1"
		trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(db, "", 0), DB: db}
		ctx := context.Background()

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "gen-1"); err != nil {
				b.Fatalf("Trigger() error = %v", err)
			}
		}
		b.ReportMetric(float64(db.canonicalScans)/float64(b.N), "canonical_scans/op")
	})

	b.Run("unchanged_tf_gate", func(b *testing.B) {
		db := newRepoDriftFakeDB()
		repoScope := "repo:github.com/example/infra"
		db.scopeKinds[repoScope] = string(scope.KindRepository)
		db.activeGen[repoScope] = "gen-1"
		db.files = []repoDriftFakeFile{{
			factID: "f-1", scopeID: repoScope, generationID: "gen-1", stableFactKey: "file:main.tf",
			repoID: "infra", relativePath: "main.tf", observedAt: now,
			contextJSON: makeS3BackendFactJSON("tf-prod", "app.tfstate", true),
		}}
		trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(db, "", 0), DB: db}
		ctx := context.Background()
		if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "gen-1"); err != nil {
			b.Fatalf("warmup Trigger() error = %v", err)
		}
		scansBefore := db.canonicalScans

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "gen-1"); err != nil {
				b.Fatalf("Trigger() error = %v", err)
			}
		}
		b.ReportMetric(float64(db.canonicalScans-scansBefore)/float64(b.N), "canonical_scans/op")
	})
}

// BenchmarkTriggerConfigStateDriftForRepositoryBatchedBackends is a unit-level
// fake-DB microbenchmark proving O(1) canonical_scans/op across 1 and 20 owned
// backends in Go code (see drift_repo_reopen_trigger_perf_live_helpers_test.go for
// live PostgreSQL p50/p95 measurements and plan assertions).
func BenchmarkTriggerConfigStateDriftForRepositoryBatchedBackends(b *testing.B) {
	for _, count := range []int{1, 20} {
		b.Run(fmt.Sprintf("backends_%d", count), func(b *testing.B) {
			now := time.Date(2026, time.December, 6, 17, 0, 0, 0, time.UTC)
			db := newRepoDriftFakeDB()
			repoScope := "repo:github.com/example/bench"
			db.scopeKinds[repoScope] = string(scope.KindRepository)

			var backendsJSON []string
			for i := 0; i < count; i++ {
				key := fmt.Sprintf("s%02d.tfstate", i)
				s, err := scope.NewTerraformStateSnapshotScope("", "s3", fmt.Sprintf("s3://bench/%s", key), nil)
				if err != nil {
					b.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
				}
				db.scopeKinds[s.ScopeID] = string(scope.KindStateSnapshot)
				db.activeGen[s.ScopeID] = fmt.Sprintf("sg-%02d", i)
				backendsJSON = append(backendsJSON, fmt.Sprintf(`{"backend_kind":"s3","bucket":"bench","bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`, key))
			}
			db.files = []repoDriftFakeFile{{
				factID: "f-bench", scopeID: repoScope, generationID: "gen-init", stableFactKey: "file:main.tf",
				repoID: "bench", relativePath: "main.tf", observedAt: now,
				contextJSON: fmt.Sprintf(`{"terraform_backends":[%s],"terraform_resources":[],"terraform_variables":[],"terraform_locals":[]}`, strings.Join(backendsJSON, ",")),
			}}
			trigger := ConfigStateDriftRuntimeTrigger{Queue: reducerqueue.NewReducerQueue(db, "", 0), DB: db}
			ctx := context.Background()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				genID := fmt.Sprintf("gen-%d", i)
				db.activeGen[repoScope] = genID
				db.files[0].generationID = genID
				// Vary resource address so fingerprint misses gate cleanly every iteration.
				db.files[0].contextJSON = fmt.Sprintf(
					`{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.r_%d","resource_type":"aws_s3_bucket","resource_name":"r_%d"}],"terraform_variables":[],"terraform_locals":[]}`,
					strings.Join(backendsJSON, ","), i, i,
				)
				if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, genID); err != nil {
					b.Fatalf("Trigger(%s) error = %v", genID, err)
				}
			}
			b.ReportMetric(float64(db.canonicalScans)/float64(b.N), "canonical_scans/op")
		})
	}
}
