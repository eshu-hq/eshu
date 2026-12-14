// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workitem owns the work_item_read_model reducer domain (#12262):
// it projects one scope generation's committed Jira work_item.record and
// work_item.external_link facts into work_items_current.
//
// [Handler.Handle] loads the generation's own work item facts, decodes them
// through the contracts seam, and hands one write to [Writer] (the
// storage/postgres/workitem/readmodel store). A record becomes one row; its
// external links (matched by provider work item id, else by work item key)
// become the row's external_links and linked_repository_ids. A tombstoned
// record becomes a fenced deletion. The Jira collector is incremental, so a
// generation carries only the issues that changed and nothing is pruned. A
// malformed fact is quarantined as input_invalid while the rest still
// project; a load or write error fails the intent. Each stored link also
// carries a tracking url_fingerprint for the incident bridge (#12263).
//
// When [Handler] has a [GraphProjector], a committed, non-superseded write is
// then projected into the Neo4j work item graph by the graphmodel subpackage
// (#12263). A projection error fails the intent so the queue retries it.
//
// The handler records eshu_dp_current_state_read_model_rows_total
// {table="work_items_current"}, span attributes
// read_model.fence_rejection_reason, read_model.stale_skipped, and
// read_model.orphan_links, and the "work item read model projection
// completed" log.
package workitem
