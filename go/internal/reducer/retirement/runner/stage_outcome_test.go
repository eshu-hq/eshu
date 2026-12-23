// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

func parkStage(err error) runner.Stage {
	return stageFunc(func(context.Context, *pgretirement.ClaimedRetirement) error { return err })
}

func TestRunOnceParkErrorParksBlockedWithReason(t *testing.T) {
	t.Parallel()
	next := time.Now().Add(10 * time.Minute).Truncate(time.Second)
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.ParkError{
		Reason: "projector_lease_live", NextAttemptAt: next, Detail: "1 live projector lease",
	})}
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce park: %v (a designed park is not a runner error)", err)
	}
	if !res.Parked || res.Failed || res.StagesRun != 0 {
		t.Fatalf("result = %+v, want Parked with no completed stage", res)
	}
	if len(store.parkReasons) != 1 || store.parkReasons[0] != "projector_lease_live" || !store.parked[0].Equal(next) {
		t.Fatalf("parked = %v reasons = %v, want one projector_lease_live at %v", store.parked, store.parkReasons, next)
	}

	// A wrapped ParkError still matches through errors.As.
	store = &fakeStore{rec: claimed("")}
	r = newRunner(store)
	r.Stages = []runner.Stage{parkStage(fmt.Errorf("quiesce: %w", &runner.ParkError{Reason: "shared_lease_live", NextAttemptAt: next}))}
	res, err = r.RunOnce(context.Background())
	if err != nil || !res.Parked || store.parkReasons[0] != "shared_lease_live" {
		t.Fatalf("wrapped park = %+v, %v reasons=%v", res, err, store.parkReasons)
	}

	// Park losing the lease leaves the row to its new owner, unparked.
	store = &fakeStore{rec: claimed(""), parkErr: pgretirement.ErrLeaseLost}
	r = newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.ParkError{Reason: "reducer_lease_live", NextAttemptAt: next})}
	res, err = r.RunOnce(context.Background())
	if err != nil || res.Parked {
		t.Fatalf("lease-lost park = %+v, %v; want unparked nil", res, err)
	}

	// Any other Park failure surfaces as a runner error.
	parkErr := errors.New("park db boom")
	store = &fakeStore{rec: claimed(""), parkErr: parkErr}
	r = newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.ParkError{Reason: "reducer_lease_live", NextAttemptAt: next})}
	res, err = r.RunOnce(context.Background())
	if !errors.Is(err, parkErr) || res.Parked {
		t.Fatalf("park failure = %+v, %v; want wrapped park error", res, err)
	}
}

func TestRunOnceFailErrorFailsClosed(t *testing.T) {
	t.Parallel()
	cause := errors.New("counts boom")
	store := &fakeStore{rec: claimed("")}
	r := newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.FailError{
		FailureClass: "quiesce_not_reached", Details: []byte(`{"live_generations":1}`), Cause: cause,
	})}
	res, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce fail: %v (a designed fail is not a runner error)", err)
	}
	if !res.Failed || res.Parked {
		t.Fatalf("result = %+v, want Failed only", res)
	}
	if len(store.failed) != 1 || store.failed[0] != "quiesce_not_reached" ||
		string(store.failDetails[0]) != `{"live_generations":1}` || len(store.parked) != 0 {
		t.Fatalf("failed = %v details = %s parked = %v", store.failed, store.failDetails, store.parked)
	}

	// FailError unwraps to its cause and formats with or without cause;
	// ParkError formats with or without detail.
	failErr := &runner.FailError{FailureClass: "x", Cause: cause}
	if !errors.Is(failErr, cause) || failErr.Error() != "repository retirement fail x: counts boom" {
		t.Fatalf("FailError unwrap/message = %q", failErr.Error())
	}
	if got := (&runner.FailError{FailureClass: "x"}).Error(); got != "repository retirement fail x" {
		t.Fatalf("FailError without cause = %q", got)
	}
	if got := (&runner.ParkError{Reason: "shared_lease_live", Detail: "2 leases"}).Error(); got != "repository retirement park shared_lease_live: 2 leases" {
		t.Fatalf("ParkError with detail = %q", got)
	}
	if got := (&runner.ParkError{Reason: "shared_lease_live"}).Error(); got != "repository retirement park shared_lease_live" {
		t.Fatalf("ParkError without detail = %q", got)
	}

	// Fail losing the lease reports not failed; the takeover owns the row.
	store = &fakeStore{rec: claimed(""), failErr: pgretirement.ErrLeaseLost}
	r = newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.FailError{FailureClass: "missing_graph_capture"})}
	res, err = r.RunOnce(context.Background())
	if err != nil || res.Failed {
		t.Fatalf("lease-lost fail = %+v, %v; want not failed, nil", res, err)
	}

	// A generic Fail error also reports not failed and returns nil, like the
	// plan-hash mismatch path: the row stays for its lease expiry.
	store = &fakeStore{rec: claimed(""), failErr: errors.New("fail db boom")}
	r = newRunner(store)
	r.Stages = []runner.Stage{parkStage(&runner.FailError{FailureClass: "missing_graph_capture"})}
	res, err = r.RunOnce(context.Background())
	if err != nil || res.Failed {
		t.Fatalf("fail-write error = %+v, %v; want not failed, nil", res, err)
	}
}

func TestRunOnceStopsHeartbeatBeforeDesignedParkAndFail(t *testing.T) {
	t.Parallel()
	// Designed park: heartbeat must not fire while Park runs.
	var inPark atomic.Bool
	var hbDuringPark atomic.Int64
	store := &fakeStore{rec: claimed("")}
	store.heartbeatFn = func(int) error {
		if inPark.Load() {
			hbDuringPark.Add(1)
			return pgretirement.ErrLeaseLost
		}
		return nil
	}
	store.parkFn = func(context.Context, time.Time) error {
		inPark.Store(true)
		defer inPark.Store(false)
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	r := newRunner(store)
	r.Config.HeartbeatInterval = 2 * time.Millisecond
	r.Stages = []runner.Stage{parkStage(&runner.ParkError{Reason: "shared_lease_live", NextAttemptAt: time.Now().Add(time.Minute)})}
	if res, err := r.RunOnce(context.Background()); err != nil || !res.Parked {
		t.Fatalf("designed park race: res=%+v err=%v", res, err)
	}
	if hbDuringPark.Load() != 0 {
		t.Fatalf("heartbeat fired %d times during designed Park", hbDuringPark.Load())
	}

	// Designed fail: heartbeat must not fire while Fail runs.
	var inFail atomic.Bool
	var hbDuringFail atomic.Int64
	store = &fakeStore{rec: claimed("")}
	store.heartbeatFn = func(int) error {
		if inFail.Load() {
			hbDuringFail.Add(1)
			return pgretirement.ErrLeaseLost
		}
		return nil
	}
	store.failFn = func(string) error {
		inFail.Store(true)
		defer inFail.Store(false)
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	r = newRunner(store)
	r.Config.HeartbeatInterval = 2 * time.Millisecond
	r.Stages = []runner.Stage{parkStage(&runner.FailError{FailureClass: "quiesce_not_reached"})}
	if res, err := r.RunOnce(context.Background()); err != nil || !res.Failed {
		t.Fatalf("designed fail race: res=%+v err=%v", res, err)
	}
	if hbDuringFail.Load() != 0 {
		t.Fatalf("heartbeat fired %d times during designed Fail", hbDuringFail.Load())
	}
}
