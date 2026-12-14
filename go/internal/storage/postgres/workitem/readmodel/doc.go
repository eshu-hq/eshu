// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel persists work_items_current, the #12262 current-state
// read model of Jira issues created by migration 501.
//
// One row is one issue, keyed by (scope_id, provider, provider_work_item_id),
// the collector's own work_item.record identity; work_item_key is indexed
// rather than keyed because a project move changes it. [Store.Upsert] applies
// one scope generation inside a single transaction under the scope's
// work_items_current advisory lock (package fenced): items upsert under the
// #12769 generation-aware fence and tombstones delete under the same fence,
// so retries and replays converge and a late retry of an older generation
// never regresses newer state. Each item binds its own fact's generation. The
// Jira collector is incremental (JQL updated-since windows), so a generation
// carries only changed issues and the store never prunes absent rows. A write
// whose generation is no longer the scope's active generation changes nothing
// and reports [Result.Superseded].
//
// [Store.ListCurrent] and [Store.ListByLinkFingerprints] read the stored
// winners back as [CurrentItem] for the work item graph projection (#12263);
// the fingerprint read probes the work_items_current_external_links_gin index
// from migration 503.
//
// [WorkItem] declares no assignee or reporter field and [ExternalLink] keeps
// only sanitized URLs and their one-way url_fingerprint. Decoding fact
// payloads and calling this writer belong to the reducer work_item_read_model
// projector; this package must not import reducer, projector, or query
// packages.
package readmodel
