// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package document

import (
	"fmt"
	"sort"
	"strings"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// AlertRuleBridgeStatements builds the AlertRule side of the DOCUMENTED_IN
// bridge (#12263 ruling F2a) for the given AlertRule uids: the
// AlertRuleSourceRetractCypher batches, then the AlertRuleSourceMergeCypher
// batches. The observability topology writer runs them after its AlertRule
// node upserts, so the bridge converges whichever of the rule and the
// document is written last. Blank uids are dropped and duplicates collapse;
// no uid means no statement. A batchSize of 0 or less uses
// sourcecypher.DefaultBatchSize.
func AlertRuleBridgeStatements(alertRuleUIDs []string, batchSize int) []sourcecypher.Statement {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	seen := make(map[string]struct{}, len(alertRuleUIDs))
	uids := make([]string, 0, len(alertRuleUIDs))
	for _, uid := range alertRuleUIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		uids = append(uids, uid)
	}
	if len(uids) == 0 {
		return nil
	}
	sort.Strings(uids)
	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, map[string]any{"uid": uid, "evidence_source": docgraph.EvidenceSourceAlertRule})
	}
	stmts := alertRuleBridgeBatch(AlertRuleSourceRetractCypher, rows, batchSize, sourcecypher.OperationCanonicalRetract, "edge_retract DOCUMENTED_IN alert_rule_source")
	return append(stmts, alertRuleBridgeBatch(AlertRuleSourceMergeCypher, rows, batchSize, sourcecypher.OperationCanonicalUpsert, "edge_merge DOCUMENTED_IN alert_rule_source")...)
}

// alertRuleBridgeBatch splits rows into UNWIND statements tagged with this
// writer's phase and the AlertRule anchor label. Each batch gets its own
// copy of the rows slice so two statements never share one backing array.
func alertRuleBridgeBatch(cypher string, rows []map[string]any, batchSize int, operation sourcecypher.Operation, step string) []sourcecypher.Statement {
	stmts := sourcecypher.BuildBatchedStatements(cypher, append([]map[string]any(nil), rows...), batchSize)
	for i := range stmts {
		stmts[i].Operation = operation
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = docgraph.AnchorAlertRule
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d %s", docgraph.AnchorAlertRule, len(stmts[i].Parameters["rows"].([]map[string]any)), step,
		)
	}
	return stmts
}
