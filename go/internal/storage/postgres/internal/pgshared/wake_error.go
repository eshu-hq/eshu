// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// DefaultWinnersWakeLockTimeout bounds how long the winners
// watermark-advance save waits on a parked consumer row lock (#10876),
// mirroring the #7597 activation wake. A 55P03 fails the tick retryably; the
// maintainer re-ticks on its ordinary cadence and the stamp is idempotent.
const DefaultWinnersWakeLockTimeout = 2 * time.Second

// WinnersWakeLockTimeoutSQL pins the providing save's lock wait before the
// wake runs. SET LOCAL keeps it inside the tick's transaction.
const WinnersWakeLockTimeoutSQL = `SELECT set_config('lock_timeout', $1, true)`

// WinnersWakeContentionError reports a winners watermark-advance save that
// hit lock_timeout (55P03) or a deadlock (40P01) around the in-tx wake and
// rolled back. It is Retryable with no class, so the tick retries on the
// maintainer's ordinary cadence without touching any queue budget; the stamp
// and the wake are both idempotent.
type WinnersWakeContentionError struct {
	err error
}

// Error names the contention.
func (e WinnersWakeContentionError) Error() string {
	return fmt.Sprintf("wake winners waiting items: lock contention, retrying: %v", e.err)
}

// Unwrap exposes the driver error.
func (e WinnersWakeContentionError) Unwrap() error { return e.err }

// Retryable opts the rolled-back tick into the maintainer's next cadence.
func (WinnersWakeContentionError) Retryable() bool { return true }

// ClassifyWinnersWakeError maps lock_timeout and deadlock failures of the
// winners in-tx wake to the retryable contention error and returns every
// other error unchanged.
func ClassifyWinnersWakeError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "55P03", "40P01": // lock_not_available, deadlock_detected
			return WinnersWakeContentionError{err: err}
		}
	}
	return err
}
