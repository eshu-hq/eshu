// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// exemptionKind is why a write trigger on a manifest table needs no row.
type exemptionKind string

const (
	// exemptDefiner: the function is SECURITY DEFINER and runs as its owner.
	exemptDefiner exemptionKind = "definer"
	// exemptColumns: an UPDATE OF trigger whose columns the manifest cannot
	// update, so the role's UPDATE never fires it.
	exemptColumns exemptionKind = "columns"
	// exemptWhen: a WHEN clause the operation cannot satisfy; the pinned
	// definition text keeps the reasoning tied to that clause.
	exemptWhen exemptionKind = "when"
	// exemptFires: the trigger fires, and its body needs no privilege (it
	// assigns NEW only). The pinned definition and body hash keep that true;
	// the operation's seed must prove it fired.
	exemptFires exemptionKind = "fires"
)

// triggerExemption is one write trigger that a manifest covers without a
// Grant.Trigger row. def is the exact pg_get_triggerdef text (when, fires);
// srcSHA256 is sha256(prosrc) of its function (fires).
type triggerExemption struct {
	kind      exemptionKind
	def       string
	srcSHA256 string
}

// Pinned trigger definitions on fact_work_items, as PostgreSQL 18 renders
// them. Change one only after reassessing every manifest that pins it.
const (
	crossScopeCompletionDef      = `CREATE TRIGGER fact_work_items_cross_scope_completion AFTER UPDATE OF status ON public.fact_work_items FOR EACH ROW WHEN (((old.stage = 'reducer'::text) AND (new.stage = 'reducer'::text) AND (old.domain = new.domain) AND (new.domain = ANY (ARRAY['aws_resource_materialization'::text, 'ci_cd_run_correlation'::text, 'cloudflare_resource_materialization'::text, 'code_function_summary'::text, 'container_image_identity'::text, 'gcp_resource_materialization'::text, 'iam_can_perform_materialization'::text, 'workload_cloud_relationship_materialization'::text, 'workload_materialization'::text])) AND (old.status = ANY (ARRAY['claimed'::text, 'running'::text])) AND (new.status = 'succeeded'::text) AND (old.cross_scope_completion_ack_epoch = new.cross_scope_completion_ack_epoch))) EXECUTE FUNCTION enqueue_cross_scope_completion_event()`
	enforceCrossScopeInterestDef = `CREATE TRIGGER fact_work_items_enforce_cross_scope_interest_unbounded BEFORE UPDATE ON public.fact_work_items FOR EACH ROW WHEN (((new.stage = 'reducer'::text) AND (new.domain = 'supply_chain_impact'::text) AND (old.status = ANY (ARRAY['claimed'::text, 'running'::text])) AND (new.status = 'succeeded'::text) AND (new.cross_scope_interest_ack_epoch = old.cross_scope_interest_ack_epoch))) EXECUTE FUNCTION enforce_cross_scope_interest_unbounded_on_legacy_ack()`
	enforceCrossScopeReplayDef   = `CREATE TRIGGER fact_work_items_enforce_cross_scope_required_replay BEFORE UPDATE OF status ON public.fact_work_items FOR EACH ROW WHEN ((old.cross_scope_replay_required AND (old.stage = 'reducer'::text) AND (old.status = ANY (ARRAY['claimed'::text, 'running'::text])) AND (new.status = ANY (ARRAY['succeeded'::text, 'retrying'::text, 'dead_letter'::text, 'failed'::text])))) EXECUTE FUNCTION enforce_cross_scope_required_replay()`
	enforceProvenanceUpgradeDef  = `CREATE TRIGGER fact_work_items_enforce_provenance_edge_identity_upgrade BEFORE UPDATE OF status ON public.fact_work_items FOR EACH ROW WHEN ((old.provenance_edge_identity_upgrade_required AND new.provenance_edge_identity_upgrade_required AND (old.stage = 'reducer'::text) AND (old.status = ANY (ARRAY['claimed'::text, 'running'::text])) AND (new.status = ANY (ARRAY['succeeded'::text, 'failed'::text, 'dead_letter'::text])))) EXECUTE FUNCTION enforce_provenance_edge_identity_upgrade()`
	requireProvenanceInsertDef   = `CREATE TRIGGER fact_work_items_require_provenance_edge_identity_insert BEFORE INSERT ON public.fact_work_items FOR EACH ROW WHEN (((new.stage = 'reducer'::text) AND (new.domain = ANY (ARRAY['package_source_correlation'::text, 'container_image_identity'::text])) AND (new.status = ANY (ARRAY['pending'::text, 'retrying'::text, 'claimed'::text, 'running'::text])))) EXECUTE FUNCTION require_provenance_edge_identity_upgrade()`
	requireProvenanceUpdateDef   = `CREATE TRIGGER fact_work_items_require_provenance_edge_identity_update BEFORE UPDATE OF status, domain, stage ON public.fact_work_items FOR EACH ROW WHEN (((new.stage = 'reducer'::text) AND (new.domain = ANY (ARRAY['package_source_correlation'::text, 'container_image_identity'::text])) AND (new.status = ANY (ARRAY['pending'::text, 'retrying'::text, 'claimed'::text, 'running'::text])) AND (NOT old.provenance_edge_identity_upgrade_required))) EXECUTE FUNCTION require_provenance_edge_identity_upgrade()`
	// requireProvenanceUpgradeSrcSHA256 is sha256(prosrc) of
	// require_provenance_edge_identity_upgrade, whose body only sets
	// NEW.provenance_edge_identity_upgrade_required.
	requireProvenanceUpgradeSrcSHA256 = "3658fc474c456021409ba0c378403241aa464fa3d3d1055079c28be2d4980ca5"
)

// No operation moves a row out of claimed or running: replay takes
// dead_letter and failed rows to pending, reopen takes succeeded rows to
// pending, refinalize's upsert updates only a projector row, dead-letter
// takes dead_letter and failed rows to dead_letter, and skip takes pending,
// retrying and failed rows to dead_letter. That leaves the four WHEN
// clauses below unsatisfiable.
var factWorkItemsCommonExemptions = map[string]triggerExemption{
	"fact_work_items.fact_work_items_container_image_identity_claim_epoch_advance": {kind: exemptColumns},
	"fact_work_items.fact_work_items_cross_scope_completion":                       {kind: exemptWhen, def: crossScopeCompletionDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_interest_unbounded":       {kind: exemptWhen, def: enforceCrossScopeInterestDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_required_replay":          {kind: exemptWhen, def: enforceCrossScopeReplayDef},
	"fact_work_items.fact_work_items_enforce_provenance_edge_identity_upgrade":     {kind: exemptWhen, def: enforceProvenanceUpgradeDef},
}

// replayTriggerExemptions: a replay requeues container_image_identity and
// package_source_correlation reducer rows to pending, so the provenance
// update trigger fires; its body assigns NEW only.
var replayTriggerExemptions = withExemptions(factWorkItemsCommonExemptions, map[string]triggerExemption{
	"fact_work_items.fact_work_items_require_provenance_edge_identity_update": {
		kind: exemptFires, def: requireProvenanceUpdateDef, srcSHA256: requireProvenanceUpgradeSrcSHA256,
	},
})

// reopenTriggerExemptions: reopen touches only workload_materialization and
// submodule_pin reducer rows, outside the provenance trigger's domain list.
// On ingestion_scopes the role holds UPDATE(ingested_at) for the fence's row
// lock only; an UPDATE of that column would fire the definer-rights epoch
// trigger and none of the active_generation_id triggers (the advisory
// catalog capture, migration 375, is one of them).
var reopenTriggerExemptions = withExemptions(factWorkItemsCommonExemptions, map[string]triggerExemption{
	"fact_work_items.fact_work_items_require_provenance_edge_identity_update": {kind: exemptWhen, def: requireProvenanceUpdateDef},
	"ingestion_scopes.ingestion_scopes_advisory_catalog_dirty_capture":        {kind: exemptColumns},
	"ingestion_scopes.ingestion_scopes_container_image_identity_state_reset":  {kind: exemptColumns},
	"ingestion_scopes.ingestion_scopes_winners_dirty_capture":                 {kind: exemptColumns},
	"ingestion_scopes.scanner_advisory_scope_authority_epoch":                 {kind: exemptDefiner},
})

// refinalizeTriggerExemptions: core's refinalize writes fact_work_items only
// through the projector re-enqueue, an INSERT ... ON CONFLICT DO UPDATE that
// always writes stage projector, domain source_local and status pending on a
// row whose stage is projector, plus the succeeded-reducer DELETE. Every
// WHEN clause below needs a reducer row, and the UPDATE OF lists name no
// column the manifest updates. fact_work_items has no DELETE trigger,
// graph_projection_phase_state has one SECURITY DEFINER AFTER DELETE trigger
// (migration 415), and no other written table has a write trigger.
// recover_generations adds only admin_replay_requests, which has none, so it
// uses the same set.
var refinalizeTriggerExemptions = withExemptions(factWorkItemsCommonExemptions, map[string]triggerExemption{
	"fact_work_items.fact_work_items_require_provenance_edge_identity_update":           {kind: exemptWhen, def: requireProvenanceUpdateDef},
	"fact_work_items.fact_work_items_require_provenance_edge_identity_insert":           {kind: exemptWhen, def: requireProvenanceInsertDef},
	"graph_projection_phase_state.graph_projection_phase_state_domain_readiness_delete": {kind: exemptDefiner},
})

// deadLetterSkipTriggerExemptions: dead-letter and skip update only
// fact_work_items, and both set status to dead_letter, outside the
// provenance update trigger's WHEN list (pending, retrying, claimed,
// running). Neither inserts into fact_work_items.
var deadLetterSkipTriggerExemptions = withExemptions(factWorkItemsCommonExemptions, map[string]triggerExemption{
	"fact_work_items.fact_work_items_require_provenance_edge_identity_update": {kind: exemptWhen, def: requireProvenanceUpdateDef},
})

// noTriggerExemptions: backfill writes fact_backfill_requests and reindex
// writes runtime_ingester_control and repository_reindex_requests; with
// admin_replay_requests, none of them has a write trigger.
var noTriggerExemptions = map[string]triggerExemption{}

func withExemptions(base, extra map[string]triggerExemption) map[string]triggerExemption {
	out := maps.Clone(base)
	maps.Copy(out, extra)
	return out
}

// writeTrigger is one non-internal trigger the catalog lists on a table the
// manifest writes.
type writeTrigger struct {
	name       string
	secdef     bool
	srcSHA256  string
	def        string
	columns    []string
	viaInsert  bool
	viaUpdate  bool
	viaDelete  bool
	updateCols []string
}

// requireWriteTriggersAccounted fails unless every UPDATE trigger on a table
// the manifest updates, every INSERT trigger on a table it inserts into, and
// every DELETE trigger on a table it deletes from, is named by a
// Grant.Trigger row or carries an exemption the catalog confirms. A columns
// exemption never covers a trigger reached through INSERT or DELETE. A stale exemption, a stale Trigger row, or an unlisted trigger
// fails. Keys are "table.trigger".
func requireWriteTriggersAccounted(t *testing.T, db *liveDatabase, grants []mutation.Grant, exempt map[string]triggerExemption) {
	t.Helper()
	declared := map[string]bool{}
	found := map[string]*writeTrigger{}
	for _, g := range grants {
		if g.Trigger != "" {
			declared[g.Trigger] = true
		}
		var bit int
		switch g.Privilege {
		case mutation.PrivilegeUpdate:
			bit = 16
		case mutation.PrivilegeInsert:
			bit = 4
		case mutation.PrivilegeDelete:
			bit = 8
		default:
			continue
		}
		rows, err := db.admin.QueryContext(db.ctx, `SELECT t.tgname, p.prosecdef, encode(sha256(convert_to(p.prosrc, 'UTF8')), 'hex'), pg_get_triggerdef(t.oid),
       coalesce((SELECT string_agg(a.attname, ',' ORDER BY a.attname) FROM unnest(t.tgattr::int2[]) AS k
                 JOIN pg_attribute AS a ON a.attrelid = t.tgrelid AND a.attnum = k), '')
FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid JOIN pg_namespace AS n ON n.oid = c.relnamespace
JOIN pg_proc AS p ON p.oid = t.tgfoid
WHERE n.nspname = $1 AND c.relname = $2 AND NOT t.tgisinternal AND (t.tgtype & $3) <> 0`, g.Schema, g.Table, bit)
		if err != nil {
			t.Fatalf("list triggers on %s: %v", g.Table, err)
		}
		for rows.Next() {
			var tr writeTrigger
			var columns string
			if err := rows.Scan(&tr.name, &tr.secdef, &tr.srcSHA256, &tr.def, &columns); err != nil {
				t.Fatalf("scan trigger: %v", err)
			}
			if columns != "" {
				tr.columns = strings.Split(columns, ",")
			}
			key := g.Table + "." + tr.name
			if prior, ok := found[key]; ok {
				tr = *prior
			}
			switch bit {
			case 4:
				tr.viaInsert = true
			case 8:
				tr.viaDelete = true
			default:
				tr.viaUpdate = true
				// Union, not overwrite: a table with two UPDATE rows must compare a
				// trigger's UPDATE OF list against every column the manifest may update.
				tr.updateCols = append(slices.Clone(tr.updateCols), g.Columns...)
			}
			found[key] = &tr
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("list triggers on %s: %v", g.Table, err)
		}
		_ = rows.Close()
	}

	for name := range declared {
		if !slices.ContainsFunc(slices.Collect(maps.Values(found)), func(tr *writeTrigger) bool { return tr.name == name }) {
			t.Errorf("manifest names trigger %q, which no written table carries", name)
		}
	}
	for key, tr := range found {
		if declared[tr.name] {
			continue
		}
		ex, ok := exempt[key]
		if !ok {
			t.Errorf("write trigger %s is not accounted for: reassess the manifest under a generic plan (definer=%t columns=%v)\n%s",
				key, tr.secdef, tr.columns, tr.def)
			continue
		}
		switch ex.kind {
		case exemptDefiner:
			if !tr.secdef {
				t.Errorf("%s is exempt as SECURITY DEFINER, but its function is SECURITY INVOKER", key)
			}
		case exemptColumns:
			if tr.viaInsert || tr.viaDelete || len(tr.columns) == 0 {
				t.Errorf("%s is exempt by its UPDATE OF columns, but it fires on insert=%t delete=%t or has no column list %v",
					key, tr.viaInsert, tr.viaDelete, tr.columns)
			}
			for _, c := range tr.columns {
				if slices.Contains(tr.updateCols, c) {
					t.Errorf("%s fires on UPDATE OF %s, which the manifest updates", key, c)
				}
			}
		case exemptWhen:
			if tr.def != ex.def {
				t.Errorf("%s changed; reassess the WHEN exemption:\n got %s\nwant %s", key, tr.def, ex.def)
			}
		case exemptFires:
			if tr.def != ex.def || tr.srcSHA256 != ex.srcSHA256 {
				t.Errorf("%s changed; reassess the manifest:\n got %s sha256=%s\nwant %s sha256=%s", key, tr.def, tr.srcSHA256, ex.def, ex.srcSHA256)
			}
		default:
			t.Errorf("%s has unknown exemption kind %q", key, ex.kind)
		}
	}
	for key := range exempt {
		if _, ok := found[key]; !ok {
			t.Errorf("exemption %s names no trigger on a written table; drop it", key)
		}
	}
}
