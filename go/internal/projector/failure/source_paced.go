// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"

// SourcePacedRelease is the cause the projector hands to Fail when a claimed
// item's source is latched slowed and the item is released before any
// projection write (#10882 F8). It implements SourcePacedError, so the queue
// retries it without spending either attempt budget, never dead-letters it,
// and honors RetryAfter as the earliest the item may be claimed again.
type SourcePacedRelease = contractfailure.SourcePacedRelease

// ResumeBoundHint returns the resume bound err carries through any wrapping,
// or zero when it carries none.
var ResumeBoundHint = contractfailure.ResumeBoundHint

// RetryAfterHint returns the retry hint err carries through any wrapping, or
// zero when it carries none.
var RetryAfterHint = contractfailure.RetryAfterHint
