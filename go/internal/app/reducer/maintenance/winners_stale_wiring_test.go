// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Wiring proofs for the deferred standby-reader access gate and routing mode
// validation (#11306, #11938, #12921).

func staleWiringGetenv(routing string) func(string) string {
	return func(key string) string {
		if key == "ESHU_POSTGRES_READ_ROUTING" {
			return routing
		}
		return ""
	}
}

// TestOpenWinnersStaleAccessRetriesReaderUnavailableBounded is the #11306
// regression test: a reader that is briefly unreachable must not fail the
// open fast. The first two attempts fail with the reader-unavailable
// sentinel, the third succeeds, and the wrapper must ride out the outage.
// A reader that stays unreachable past the bound must stop retrying and
// fail loudly with the same prefix, never silently fall back to the writer.
func TestOpenWinnersStaleAccessRetriesReaderUnavailableBounded(t *testing.T) {
	t.Parallel()

	transientAttempts := 0
	transientOpen := func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error) {
		transientAttempts++
		if transientAttempts <= 2 {
			return nil, fmt.Errorf("replica restarting: %w", db.ErrReaderUnavailable)
		}
		return nil, nil
	}
	if _, err := OpenWinnersStaleAccessWithRetry(context.Background(), pgaccess.Config{}, nil, transientOpen, nil); err != nil {
		t.Fatalf("transient reader outage: error = %v, want nil after the reader recovers", err)
	}
	if transientAttempts != 3 {
		t.Fatalf("transient reader outage: attempts = %d, want 3 (two retries, then success)", transientAttempts)
	}

	pastBound, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	boundAttempts := 0
	alwaysDown := func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error) {
		boundAttempts++
		return nil, fmt.Errorf("replica down: %w", db.ErrReaderUnavailable)
	}
	_, err := OpenWinnersStaleAccessWithRetry(pastBound, pgaccess.Config{}, nil, alwaysDown, nil)
	if err == nil {
		t.Fatal("past-bound reader outage: error = nil, want a loud failure, never a silent fallback")
	}
	if !strings.Contains(err.Error(), "supply chain impact winners stale access") {
		t.Fatalf("past-bound reader outage: error = %v, want the stale-access prefix so the exit matches today's failure", err)
	}
	if boundAttempts < 2 {
		t.Fatalf("past-bound reader outage: attempts = %d, want at least 2, proving the wrapper retried before giving up", boundAttempts)
	}
}

// TestOpenWinnersStaleAccessLogsRetrySignal pins the #11306 operator signal:
// every wait logs its attempt and reason, so the startup wait and its cause
// stay visible while the status server reports not-ready.
func TestOpenWinnersStaleAccessLogsRetrySignal(t *testing.T) {
	t.Parallel()

	var buf lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	attempts := 0
	flaky := func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error) {
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("replica restarting: %w", db.ErrReaderUnavailable)
		}
		return nil, nil
	}
	if _, err := OpenWinnersStaleAccessWithRetry(context.Background(), pgaccess.Config{}, nil, flaky, logger); err != nil {
		t.Fatalf("transient reader outage: error = %v, want nil after the reader recovers", err)
	}
	out := buf.String()
	if !strings.Contains(out, "winners stale access waiting for reader") {
		t.Fatalf("retry wait: log = %q, want the waiting message", out)
	}
	for _, want := range []string{`"attempt":1`, `"retry_in":250000000`, `"reason":`} {
		if !strings.Contains(out, want) {
			t.Fatalf("retry wait: log = %q, want field %s", out, want)
		}
	}
}

// TestWinnersStaleAccessRoutingError pins the build-time fail-fast: a bogus
// or retired routing mode is a startup error naming the value, never a silent
// writer-backed run. Off and lsn-fenced pass validation.
func TestWinnersStaleAccessRoutingError(t *testing.T) {
	t.Parallel()

	for routing, wantErr := range map[string]bool{
		"":              false,
		"off":           false,
		"lsn-fenced":    false,
		"stale-audits":  true,
		"staged-audits": true,
		"sometimes":     true,
		"LSN-FENCED":    true,
	} {
		err := WinnersStaleAccessRoutingError(staleWiringGetenv(routing))
		if (err != nil) != wantErr {
			t.Fatalf("routing %q: error = %v, want error %v (bogus or retired modes must fail at build, never serve writer-backed)", routing, err, wantErr)
		}
	}
	if err := WinnersStaleAccessRoutingError(staleWiringGetenv("sometimes")); err == nil ||
		!strings.Contains(err.Error(), `"sometimes"`) {
		t.Fatalf("bogus routing: error = %v, want the offending value named", err)
	}
}

// stubWinnersRunner records Run calls for the deferred-gate tests.
type stubWinnersRunner struct {
	ran int
	err error
}

func (s *stubWinnersRunner) Run(context.Context) error {
	s.ran++
	return s.err
}

// TestOpenWinnersStaleAccessGateProbe pins the /readyz contract: the probe
// passes when routing never admitted the scans, fails while an admitted gate
// is still waiting, and passes once the access is attached.
func TestOpenWinnersStaleAccessGateProbe(t *testing.T) {
	t.Parallel()

	off := NewWinnersStaleAccessDeferred(false, nil, nil)
	if err := off.ReadinessProbe().Check(context.Background()); err != nil {
		t.Fatalf("routing off: probe = %v, want ready (nothing to wait for)", err)
	}

	waiting := NewWinnersStaleAccessDeferred(true, nil, nil)
	if err := waiting.ReadinessProbe().Check(context.Background()); err == nil {
		t.Fatal("admitted gate before attach: probe = nil, want not-ready while waiting for the reader")
	}
	waiting.ready.Store(true)
	if err := waiting.ReadinessProbe().Check(context.Background()); err != nil {
		t.Fatalf("admitted gate after attach: probe = %v, want ready", err)
	}
}

// TestOpenWinnersStaleAccessRunnerDefersOpen pins the startup order: the
// Runner opens (with retry) before the inner service runs, skips the attach
// when there is no access, and returns the loud open error without running
// the inner service when the reader stays unreachable.
func TestOpenWinnersStaleAccessRunnerDefersOpen(t *testing.T) {
	t.Parallel()

	opened := 0
	noop := func() {}
	off := NewWinnersStaleAccessDeferred(false,
		func(context.Context) (*pgaccess.Access, func(), error) {
			opened++
			return nil, noop, nil
		},
		func(*pgaccess.Access) error {
			t.Error("attach must not run when routing is off")
			return nil
		},
	)
	inner := &stubWinnersRunner{}
	if err := off.WrapRunner(inner, nil).Run(context.Background()); err != nil {
		t.Fatalf("routing off: Run = %v, want nil", err)
	}
	if opened != 0 || inner.ran != 1 {
		t.Fatalf("routing off: opened = %d, inner runs = %d, want 0 and 1 (straight passthrough, no I/O)", opened, inner.ran)
	}

	// A nil access skips the attach: only routing off opens nothing, and a
	// non-nil access needs a live backend, so the attach body itself is
	// covered by review and the existing live-gated suites.
	admitted := NewWinnersStaleAccessDeferred(true,
		func(context.Context) (*pgaccess.Access, func(), error) {
			return nil, noop, nil
		},
		func(*pgaccess.Access) error {
			t.Error("attach must not run without an access")
			return nil
		},
	)
	ready := &stubWinnersRunner{}
	if err := admitted.WrapRunner(ready, nil).Run(context.Background()); err != nil {
		t.Fatalf("admitted gate, nil access: Run = %v, want nil", err)
	}
	if ready.ran != 1 {
		t.Fatalf("admitted gate, nil access: inner runs = %d, want 1", ready.ran)
	}
	if err := admitted.ReadinessProbe().Check(context.Background()); err != nil {
		t.Fatalf("admitted gate after Run: probe = %v, want ready", err)
	}

	loud := fmt.Errorf("supply chain impact winners stale access: %w", fmt.Errorf("replica down: %w", db.ErrReaderUnavailable))
	failing := NewWinnersStaleAccessDeferred(true,
		func(context.Context) (*pgaccess.Access, func(), error) {
			return nil, nil, loud
		},
		func(*pgaccess.Access) error {
			t.Error("attach must not run when the open failed")
			return nil
		},
	)
	blocked := &stubWinnersRunner{}
	if err := failing.WrapRunner(blocked, nil).Run(context.Background()); err == nil {
		t.Fatal("admitted gate, open failed: Run = nil, want the loud error, never a silent start")
	} else if err.Error() != loud.Error() {
		t.Fatalf("admitted gate, open failed: Run = %v, want the same wrapped error %v", err, loud)
	}
	if blocked.ran != 0 {
		t.Fatalf("admitted gate, open failed: inner runs = %d, want 0 (no service without the reader)", blocked.ran)
	}
	if err := failing.ReadinessProbe().Check(context.Background()); err == nil {
		t.Fatal("admitted gate, open failed: probe = nil, want not-ready")
	}
}

// TestOpenWinnersStaleAccessRunnerServesAfterRecovery is the #11306
// startup-level proof at unit scope: with the reader down the Runner waits
// (probe not-ready, no restart, no serve), and once the reader recovers the
// same Run establishes access and serves (inner runs, probe ready). A real
// process boot against a live replica stays NOT_CHECKED and rides the CI
// live legs.
func TestOpenWinnersStaleAccessRunnerServesAfterRecovery(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	noop := func() {}
	recovering := NewWinnersStaleAccessDeferred(true,
		func(context.Context) (*pgaccess.Access, func(), error) {
			<-release
			return nil, noop, nil
		},
		func(*pgaccess.Access) error {
			t.Error("attach must not run without an access")
			return nil
		},
	)
	served := &stubWinnersRunner{}
	done := make(chan error, 1)
	go func() { done <- recovering.WrapRunner(served, nil).Run(context.Background()) }()

	if err := recovering.ReadinessProbe().Check(context.Background()); err == nil {
		t.Fatal("reader down: probe = nil, want not-ready while the Runner waits (no serve before the reader)")
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reader recovered: Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("reader recovered: Run did not return within 10s")
	}
	if served.ran != 1 {
		t.Fatalf("reader recovered: inner runs = %d, want 1 (same process serves, no restart)", served.ran)
	}
	if err := recovering.ReadinessProbe().Check(context.Background()); err != nil {
		t.Fatalf("reader recovered: probe = %v, want ready", err)
	}
}

// TestOpenWinnersStaleAccessRunnerShutdownDuringWait pins the #11346
// shutdown semantics: a parent cancel during the bounded wait is a clean
// shutdown (nil), not a startup failure. Budget expiry on a live parent
// keeps the loud error (covered by the bounded test).
func TestOpenWinnersStaleAccessRunnerShutdownDuringWait(t *testing.T) {
	t.Parallel()

	var buf lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	alwaysDown := func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error) {
		return nil, fmt.Errorf("replica down: %w", db.ErrReaderUnavailable)
	}
	shutting := NewWinnersStaleAccessDeferred(true,
		func(openCtx context.Context) (*pgaccess.Access, func(), error) {
			access, err := OpenWinnersStaleAccessWithRetry(openCtx, pgaccess.Config{}, nil, alwaysDown, logger)
			if err != nil {
				return nil, nil, err
			}
			return access, func() {}, nil
		},
		func(*pgaccess.Access) error {
			t.Error("attach must not run when the open never succeeded")
			return nil
		},
	)
	served := &stubWinnersRunner{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- shutting.WrapRunner(served, logger).Run(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(buf.String(), "winners stale access waiting for reader") {
		if time.Now().After(deadline) {
			t.Fatal("reader down: no wait logged within 10s, the Runner never entered the retry")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := shutting.ReadinessProbe().Check(context.Background()); err == nil {
		t.Fatal("reader down: probe = nil, want not-ready while the Runner waits")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown during wait: Run = %v, want nil (clean shutdown, not a startup failure)", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown during wait: Run did not return within 10s of cancel")
	}
	if served.ran != 0 {
		t.Fatalf("shutdown during wait: inner runs = %d, want 0", served.ran)
	}
	if err := shutting.ReadinessProbe().Check(context.Background()); err == nil {
		t.Fatal("shutdown during wait: probe = nil, want not-ready (access never established)")
	}
	if out := buf.String(); !strings.Contains(out, "winners stale access wait canceled by shutdown") {
		t.Fatalf("shutdown during wait: log = %q, want the distinct shutdown line", out)
	}
}

// TestOpenWinnersStaleAccessDoesNotRetryOtherErrors guards the retry
// predicate: only errors.Is(db.ErrReaderUnavailable) retries. A dead writer
// or bad config must fail on the first attempt, exactly as the single-shot
// open did.
func TestOpenWinnersStaleAccessDoesNotRetryOtherErrors(t *testing.T) {
	t.Parallel()

	attempts := 0
	writerDown := func(context.Context, pgaccess.Config, pgaccess.Observer) (*pgaccess.Access, error) {
		attempts++
		return nil, fmt.Errorf("writer bootstrap: connection refused")
	}
	_, err := OpenWinnersStaleAccessWithRetry(context.Background(), pgaccess.Config{}, nil, writerDown, nil)
	if err == nil {
		t.Fatal("non-retryable open error: error = nil, want the failure to surface")
	}
	if attempts != 1 {
		t.Fatalf("non-retryable open error: attempts = %d, want 1 (no retry without the reader sentinel)", attempts)
	}
}
