// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workitem builds the work_item_read_model reducer intent from one
// immutable scope generation (eshu-hq/eshu#12262). When the generation
// carries at least one work_item.record or work_item.external_link fact, it
// asks the reducer to project that generation into the work_items_current
// Postgres read model once. The anchor is the earliest such fact in original
// input order. Metadata-only work-item kinds never trigger. Only envelope
// metadata is read; no payload is decoded. Root projector assembly owns
// lookup construction and lifetime, invocation order, queue writes, retries,
// and telemetry.
package workitem
