// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package document

import (
	"context"
	"strings"
	"testing"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
)

// The AlertRule side of the DOCUMENTED_IN bridge (#12263 ruling F2a) must
// anchor on the AlertRule uid constraint, seek the document through the
// documentation_document_source_url index, and keep the exactly-one-holder
// guard of the document side.
func TestAlertRuleSourceBridgeCypherShapes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cypher string
		want   []string
	}{
		"source_retract": {AlertRuleSourceRetractCypher, []string{
			"MATCH (a:AlertRule {uid: row.uid})-[e:DOCUMENTED_IN]->(d:DocumentationDocument)",
			"WHERE e.evidence_source = row.evidence_source",
			"OPTIONAL MATCH (twin:DocumentationDocument {source_url: d.source_url})",
			"WHERE coalesce(d.source_url, '') <> ''",
			"holders <> 1 OR coalesce(a.runbook_url, '') <> d.source_url",
			"DELETE e",
		}},
		"source_merge": {AlertRuleSourceMergeCypher, []string{
			"MATCH (a:AlertRule {uid: row.uid})",
			"WHERE coalesce(a.runbook_url, '') <> ''",
			"MATCH (n:DocumentationDocument {source_url: a.runbook_url})",
			"WHERE size(holders) = 1",
			"MERGE (a)-[e:DOCUMENTED_IN]->(n)",
			alertRuleBridgeOnCreate,
		}},
	} {
		for _, want := range c.want {
			if !strings.Contains(c.cypher, want) {
				t.Errorf("%s cypher missing %q:\n%s", name, want, c.cypher)
			}
		}
	}
	for name, cypher := range map[string]string{"source_merge": AlertRuleSourceMergeCypher, "document_merge": AlertRuleMergeCypher} {
		if strings.Contains(cypher, "MERGE (a:AlertRule") || strings.Contains(cypher, "MERGE (n:DocumentationDocument") {
			t.Errorf("%s bridge must never create an endpoint:\n%s", name, cypher)
		}
	}
}

// Both bridge merges stamp the same edge properties from the document node,
// so the document-first and rule-first orders produce one identical edge.
func TestAlertRuleBridgeMergesShareEdgeProperties(t *testing.T) {
	t.Parallel()
	for name, cypher := range map[string]string{"source_merge": AlertRuleSourceMergeCypher, "document_merge": AlertRuleMergeCypher} {
		if !strings.HasSuffix(cypher, alertRuleBridgeOnCreate) {
			t.Errorf("%s merge does not end with the shared edge property clause:\n%s", name, cypher)
		}
	}
	for _, want := range []string{"e.scope_id = n.scope_id", "e.generation_id = n.generation_id", "e.evidence_source = row.evidence_source", "e.match_basis = 'exact_runbook_url'"} {
		if !strings.Contains(alertRuleBridgeOnCreate, want) {
			t.Errorf("shared edge property clause missing %q", want)
		}
	}
}

// A document with no URL must not seek every other URL-less document as a
// twin (#12263 M5): the twin lookup is guarded so an empty-URL document only
// clears its own bridge edges.
func TestAlertRuleRetractGuardsTheTwinLookupOnAURL(t *testing.T) {
	t.Parallel()
	const guarded = "OPTIONAL MATCH (twin:DocumentationDocument {source_url: n.source_url})\nWHERE coalesce(n.source_url, '') <> ''"
	if !strings.Contains(AlertRuleRetractCypher, guarded) {
		t.Fatalf("document-side retract twin lookup is not URL-guarded:\n%s", AlertRuleRetractCypher)
	}
	if !strings.Contains(AlertRuleMergeCypher, "coalesce(n.source_url, '') <> ''") {
		t.Fatalf("document-side merge twin lookup is not URL-guarded:\n%s", AlertRuleMergeCypher)
	}
}

// A document without a canonical URI stores source_url as null, never "",
// so the source_url index holds no shared empty key (#12263 M5).
func TestWriteDocumentGraphStoresNullSourceURLWhenAbsent(t *testing.T) {
	t.Parallel()
	write := sampleWrite()
	write.Documents[0].SourceURL = "  "
	write.Documents[0].Properties["source_url"] = ""
	exec := &recordingExecutor{}
	if _, err := NewDocumentGraphWriter(exec, 0).WriteDocumentGraph(context.Background(), write); err != nil {
		t.Fatal(err)
	}
	node := exec.stmts[0].Parameters["rows"].([]map[string]any)[0]
	if value, present := node["source_url"]; !present || value != nil {
		t.Fatalf("row source_url = %#v (present %v), want an explicit nil", value, present)
	}
	props := node["props"].(map[string]any)
	if value, present := props["source_url"]; !present || value != nil {
		t.Fatalf("props source_url = %#v (present %v), want an explicit nil", value, present)
	}
}

// A document with a URL keeps it on both the row and the props.
func TestWriteDocumentGraphKeepsAPresentSourceURL(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewDocumentGraphWriter(exec, 0).WriteDocumentGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	node := exec.stmts[0].Parameters["rows"].([]map[string]any)[0]
	if node["source_url"] != "https://wiki.invalid/1" || node["props"].(map[string]any)["source_url"] != "https://wiki.invalid/1" {
		t.Fatalf("node row = %#v", node)
	}
}

// AlertRuleBridgeStatements builds the rule-side retract then merge, one row
// per AlertRule uid, stamped with this bridge's evidence source.
func TestAlertRuleBridgeStatementsBuildRetractThenMerge(t *testing.T) {
	t.Parallel()
	stmts := AlertRuleBridgeStatements([]string{"rule-b", "rule-a", "rule-b", " "}, 0)
	if len(stmts) != 2 {
		t.Fatalf("statements = %d, want retract and merge", len(stmts))
	}
	if stmts[0].Cypher != AlertRuleSourceRetractCypher || stmts[1].Cypher != AlertRuleSourceMergeCypher {
		t.Fatalf("statement order = %q, %q", stmts[0].Cypher, stmts[1].Cypher)
	}
	for _, stmt := range stmts {
		rows := stmt.Parameters["rows"].([]map[string]any)
		if len(rows) != 2 || rows[0]["uid"] != "rule-a" || rows[1]["uid"] != "rule-b" {
			t.Fatalf("rows = %#v, want deduplicated sorted non-blank uids", rows)
		}
		for _, row := range rows {
			if row["evidence_source"] != docgraph.EvidenceSourceAlertRule {
				t.Fatalf("row evidence_source = %#v", row["evidence_source"])
			}
		}
	}
	if got := AlertRuleBridgeStatements(nil, 0); len(got) != 0 {
		t.Fatalf("no AlertRule wrote %d statements", len(got))
	}
}

func TestWorkItemBridgeCypherShapesAndSharedProperties(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cypher string
		want   []string
	}{
		"doc_retract": {WorkItemRetractCypher, []string{
			"MATCH (n:DocumentationDocument {uid: row.uid})",
			"WHERE " + fenceIsWinner,
			"MATCH (n)-[e:REFERENCES_WORK_ITEM]->(w:WorkItem)",
			"WHERE e.evidence_source = row.evidence_source",
			"OPTIONAL MATCH (twin:WorkItem {work_item_key: w.work_item_key})",
			"holders <> 1 OR NOT w.work_item_key IN coalesce(n.referenced_work_item_keys, [])",
			"DELETE e",
		}},
		"doc_merge": {WorkItemMergeCypher, []string{
			"MATCH (n:DocumentationDocument {uid: row.uid})",
			"WHERE " + fenceIsWinner,
			"UNWIND coalesce(n.referenced_work_item_keys, []) AS wi_key",
			"MATCH (w:WorkItem {work_item_key: wi_key})",
			"WHERE size(targets) = 1",
			"MERGE (n)-[e:REFERENCES_WORK_ITEM]->(w)",
			workItemBridgeOnCreate,
		}},
		"source_retract": {WorkItemSourceRetractCypher, []string{
			"MATCH (w:WorkItem {uid: row.uid})",
			"OPTIONAL MATCH (twin:WorkItem {work_item_key: w.work_item_key})",
			"UNWIND CASE WHEN size(twins) > 1 THEN twins ELSE [w] END AS target",
			"MATCH (n:DocumentationDocument)-[e:REFERENCES_WORK_ITEM]->(target:WorkItem)",
			"WHERE e.evidence_source = row.evidence_source",
			"DELETE e",
		}},
		"source_merge": {WorkItemSourceMergeCypher, []string{
			"MATCH (w:WorkItem {uid: row.uid})",
			"MATCH (twin:WorkItem {work_item_key: w.work_item_key})",
			"WHERE holders = 1",
			"CALL db.index.fulltext.queryNodes('documentation_document_referenced_work_item_keys_ft', '\"' + replace(replace(w.work_item_key, '\\\\', '\\\\\\\\'), '\"', '\\\\\"') + '\"') YIELD node AS n",
			"WHERE w.work_item_key IN coalesce(n.referenced_work_item_keys, [])",
			"MERGE (n)-[e:REFERENCES_WORK_ITEM]->(w)",
			workItemBridgeOnCreate,
		}},
	} {
		for _, want := range c.want {
			if !strings.Contains(c.cypher, want) {
				t.Errorf("%s cypher missing %q:\n%s", name, want, c.cypher)
			}
		}
	}
	if strings.Contains(WorkItemSourceMergeCypher, "MATCH (n:DocumentationDocument)") {
		t.Errorf("source_merge must use the fulltext index, never an unindexed DocumentationDocument label scan:\n%s", WorkItemSourceMergeCypher)
	}
	for name, cypher := range map[string]string{"doc_merge": WorkItemMergeCypher, "source_merge": WorkItemSourceMergeCypher} {
		if strings.Contains(cypher, "MERGE (w:WorkItem") || strings.Contains(cypher, "MERGE (n:DocumentationDocument") {
			t.Errorf("%s bridge must never create an endpoint:\n%s", name, cypher)
		}
		if !strings.HasSuffix(cypher, workItemBridgeOnCreate) {
			t.Errorf("%s bridge must share identical ON CREATE SET properties:\n%s", name, cypher)
		}
	}
}

func TestWorkItemBridgeStatementsBuildRetractThenMerge(t *testing.T) {
	t.Parallel()
	stmts := WorkItemBridgeStatements([]string{"work_item:b", "work_item:a", "work_item:b", " "}, 0)
	if len(stmts) != 2 {
		t.Fatalf("statements = %d, want retract and merge", len(stmts))
	}
	if stmts[0].Cypher != WorkItemSourceRetractCypher || stmts[1].Cypher != WorkItemSourceMergeCypher {
		t.Fatalf("statement order = %q, %q", stmts[0].Cypher, stmts[1].Cypher)
	}
	for _, stmt := range stmts {
		rows := stmt.Parameters["rows"].([]map[string]any)
		if len(rows) != 2 || rows[0]["uid"] != "work_item:a" || rows[1]["uid"] != "work_item:b" {
			t.Fatalf("rows = %#v, want deduplicated sorted non-blank uids", rows)
		}
		for _, row := range rows {
			if row["evidence_source"] != docgraph.EvidenceSourceWorkItem {
				t.Fatalf("row evidence_source = %#v", row["evidence_source"])
			}
		}
	}
	if got := WorkItemBridgeStatements(nil, 0); len(got) != 0 {
		t.Fatalf("no WorkItem wrote %d statements", len(got))
	}
}
