// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import "errors"

// RetryableError marks failures that should re-enter the durable queue
// instead of becoming terminal on the first failure.
type RetryableError interface {
	error
	Retryable() bool
}

// IsRetryable reports whether the supplied error earns bounded retry behavior.
// An explicit [RetryableError] in the chain decides, true or false. Without one,
// only a transient PostgreSQL SQLSTATE
// ([TransientSQLState]) is retryable.
func IsRetryable(err error) bool {
	var retryable RetryableError
	if errors.As(err, &retryable) {
		return retryable.Retryable()
	}

	_, transient := TransientSQLState(err)
	return transient
}
