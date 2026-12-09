// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// summaryRows yields one summary bucket row whose timestamps carry a
// non-UTC location, the shape pgx returns for timestamptz under a session
// time zone other than UTC.
type summaryRows struct {
	done     bool
	observed time.Time
}

func (r *summaryRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *summaryRows) Scan(dest ...any) error {
	if len(dest) != 7 {
		return fmt.Errorf("scan dest = %d, want 7", len(dest))
	}
	*dest[0].(*string) = "Deployment"
	*dest[1].(*int64) = 3
	*dest[2].(*time.Time) = r.observed
	*dest[3].(*time.Time) = r.observed.Add(-time.Hour)
	*dest[4].(*int64) = 1
	*dest[5].(*int64) = 3
	*dest[6].(*time.Time) = r.observed
	return nil
}

func (r *summaryRows) Err() error   { return nil }
func (r *summaryRows) Close() error { return nil }

type summaryQueryer struct{ rows *summaryRows }

func (q summaryQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

// TestSummarizeLiveObjectsNormalizesBucketTimestampsToUTC pins that every
// bucket timestamp is UTC, as the list rows already are, so the summary
// payload does not serialize the database session's offset.
func TestSummarizeLiveObjectsNormalizesBucketTimestampsToUTC(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("EST", -5*60*60)
	observed := time.Date(2026, 12, 8, 19, 0, 0, 0, zone)
	store := NewPostgresLiveObjectStoreWithReadStore(summaryQueryer{rows: &summaryRows{observed: observed}})
	summary, err := store.SummarizeLiveObjects(context.Background(), ResourceSummaryFilter{
		GroupBy: GroupByKind, Grant: ResourceGrant{AllScopes: true}, Limit: 2,
	})
	if err != nil {
		t.Fatalf("SummarizeLiveObjects() error = %v", err)
	}
	if len(summary.Buckets) != 1 {
		t.Fatalf("buckets = %d, want 1", len(summary.Buckets))
	}
	b := summary.Buckets[0]
	for name, ts := range map[string]time.Time{
		"latest_observed_at": b.LatestObservedAt, "earliest_observed_at": b.EarliestObservedAt,
		"max_observed_at": summary.MaxObservedAt,
	} {
		if ts.Location() != time.UTC {
			t.Errorf("%s location = %v, want UTC", name, ts.Location())
		}
		if !ts.Equal(observed) && !ts.Equal(observed.Add(-time.Hour)) {
			t.Errorf("%s = %v changed the instant", name, ts)
		}
	}
}
