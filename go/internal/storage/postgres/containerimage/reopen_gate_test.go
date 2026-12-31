// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

func TestProbeContainerIdentityEpochNilDatabase(t *testing.T) {
	t.Parallel()

	_, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{})
	if err == nil || !strings.Contains(err.Error(), "database is required") {
		t.Fatalf("ProbeContainerIdentityEpoch(nil) error = %v, want database required", err)
	}
}

func TestProbeContainerIdentityEpochPopulatesFields(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.July, 1, 10, 0, 0, 0, time.UTC)
	database := &supportLoaderFakeDB{
		queryResponses: []supportLoaderFakeRows{{
			rows: [][]any{{int64(7), sql.NullTime{Time: observed, Valid: true}, "abc123"}},
		}},
	}
	epoch, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{DB: database})
	if err != nil {
		t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
	}
	if epoch.EpochCount != 7 || epoch.EpochFingerprint != "abc123" ||
		epoch.EpochMaxObservedAt == nil || !epoch.EpochMaxObservedAt.Equal(observed) {
		t.Fatalf("epoch = %+v, want count=7 fingerprint=abc123 observed=%s", epoch, observed)
	}
}

func TestProbeContainerIdentityEpochEmptySetLeavesMaxObservedNil(t *testing.T) {
	t.Parallel()

	database := &supportLoaderFakeDB{
		queryResponses: []supportLoaderFakeRows{{
			rows: [][]any{{int64(0), sql.NullTime{}, ""}},
		}},
	}
	epoch, err := ProbeContainerIdentityEpoch(context.Background(), activefacts.Env{DB: database})
	if err != nil {
		t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
	}
	if epoch.EpochCount != 0 || epoch.EpochFingerprint != "" || epoch.EpochMaxObservedAt != nil {
		t.Fatalf("empty epoch = %+v, want zero count/fingerprint and nil MaxObservedAt", epoch)
	}
}

func TestIdentitySnapshotProbeErrorUnwraps(t *testing.T) {
	t.Parallel()

	cause := errors.New("probe query failed")
	wrapped := IdentitySnapshotProbeError{Err: cause}
	if wrapped.Error() != cause.Error() {
		t.Fatalf("Error() = %q, want %q", wrapped.Error(), cause.Error())
	}
	if !errors.Is(wrapped, cause) {
		t.Fatalf("errors.Is(wrapped, cause) = false, want true")
	}
}
