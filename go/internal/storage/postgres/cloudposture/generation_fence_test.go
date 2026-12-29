// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

func TestGenerationAwareFenceDedup(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	row := func(gen string, token int64, observed time.Time, arn string) PostureRow {
		r := samplePostureRow("res-1", observed)
		r.GenerationID = gen
		r.FencingToken = token
		r.ResourceARN = arn
		return r
	}
	cases := []struct {
		name string
		in   []PostureRow
		want string
	}{
		{"newer generation beats retried older", []PostureRow{
			row("gen-1", 2, t0, "old"), row("gen-2", 1, t0.Add(time.Minute), "new"),
		}, "new"},
		{"late retry of older does not regress newer", []PostureRow{
			row("gen-2", 1, t0.Add(time.Minute), "new"), row("gen-1", 3, t0, "old"),
		}, "new"},
		{"same generation retry beats stale lease under skew", []PostureRow{
			row("gen-1", 1, t0, "stale"), row("gen-1", 2, t0.Add(-time.Second), "retry"),
		}, "retry"},
		{"identical replay converges", []PostureRow{
			row("gen-1", 1, t0, "same"), row("gen-1", 1, t0, "same"),
		}, "same"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := normalizePostureRows("s", "gen-2", tc.in)
			if err != nil {
				t.Fatalf("normalizePostureRows: %v", err)
			}
			if len(out) != 1 || out[0].ResourceARN != tc.want {
				t.Fatalf("dedup winner = %+v, want arn %q", out, tc.want)
			}
		})
	}
	blank := row("", 1, t0, "blank")
	out, err := normalizePostureRows("s", "gen-9", []PostureRow{blank})
	if err != nil || len(out) != 1 || out[0].GenerationID != "gen-9" {
		t.Fatalf("blank generation = %+v err=%v, want gen-9", out, err)
	}
}

func TestGenerationAwareFenceSQLShape(t *testing.T) {
	t.Parallel()
	for table, sql := range map[string]string{
		"cloud_vulnerability_posture_current":     upsertPostureSQL,
		"cloud_vulnerability_findings":            upsertFindingsSQL,
		"cloud_trusted_advisor_checks_current":    upsertTAChecksSQL,
		"cloud_trusted_advisor_resources_current": upsertTAResourcesSQL,
		"cloud_account_metadata_current":          upsertAccountMetadataSQL,
	} {
		want := fenced.WinsSQL(table+".generation_id", table+".fencing_token", table+".observed_at",
			"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
		if !strings.Contains(sql, want) {
			t.Fatalf("%s upsert SQL lacks generation-aware fence:\n%s", table, sql)
		}
	}
	prunes := map[string]struct {
		sql  string
		want string
	}{
		"posture":   {pruneAbsentPostureSQL, fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$8", "$9", "$10", false)},
		"findings":  {pruneAbsentFindingsSQL, fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$5", "$6", "$7", false)},
		"ta checks": {pruneAbsentTAChecksSQL, fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$4", "$5", "$6", false)},
		"ta res":    {pruneAbsentTAResourcesSQL, fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$4", "$5", "$6", false)},
		"account":   {pruneAbsentAccountMetadataSQL, fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$4", "$5", "$6", false)},
	}
	for name, tc := range prunes {
		if !strings.Contains(tc.sql, tc.want) {
			t.Fatalf("%s prune SQL lacks generation-aware fence:\n%s", name, tc.sql)
		}
	}
	if !strings.Contains(pruneAbsentFindingsSQL, "($8::text[] IS NULL OR t.source_service = ANY($8::text[]))") {
		t.Fatalf("findings prune source-services parameter not renumbered:\n%s", pruneAbsentFindingsSQL)
	}
}
