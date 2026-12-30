// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active_test

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

const (
	// supplyChainImpactRetiredOracleHash pins the frozen oracle below.
	supplyChainImpactRetiredOracleHash = "1dd09480ccdebc55d41049fc20e8d551c951356f637901c8d134cd65499707f3"
)

//go:embed testdata/list_active_supply_chain_impact_facts_eb62fa3.sql
var supplyChainImpactRetiredOracleEmbed string

func init() {
	supplyChainImpactRetiredOracleQuery = supplyChainImpactRetiredOracleEmbed
}

func walkSupplyChainImpactRetiredOracleWithCap(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	filter supplychaincore.SupplyChainImpactFactFilter,
	maxSuppressions int,
) (supplyChainImpactOracleResult, []supplyChainImpactRecordedStatement) {
	t.Helper()
	active.NormalizeSupplyChainImpactFactFilter(&filter)
	var result supplyChainImpactOracleResult
	var statements []supplyChainImpactRecordedStatement
	if active.SupplyChainImpactFactFilterEmpty(filter) {
		return result, nil
	}
	var core, suppressions []supplyChainImpactOracleRow
	cursor, cursorIsSuppression := "", false
	for done := false; !done; {
		args := supplyChainImpactRetiredOracleArgs(filter, cursor, cursorIsSuppression)
		statements = append(statements, supplyChainImpactRecordedStatement{Query: supplyChainImpactRetiredOracleQuery, Args: args})
		page := supplyChainImpactOracleQueryRows(t, ctx, database, supplyChainImpactRetiredOracleQuery, args)
		for _, row := range page {
			isSuppression := row.FactKind == "vulnerability.suppression"
			cursor, cursorIsSuppression = row.FactID, isSuppression
			if !isSuppression {
				core = append(core, row)
				continue
			}
			if len(suppressions) == maxSuppressions {
				result.Truncated = true
				done = true
				break
			}
			suppressions = append(suppressions, row)
		}
		if len(page) < pgshared.ListFactsByKindPageSize {
			done = true
		}
	}
	var identity []supplyChainImpactOracleRow
	identityCursor := ""
	for {
		args := []any{filter.SubjectDigests, filter.ImageRefs, filter.RepositoryIDs, filter.RepositoryIDs, filter.RepositoryIDs, identityCursor, pgshared.ListFactsByKindPageSize}
		statements = append(statements, supplyChainImpactRecordedStatement{Query: active.ListCurrentContainerImageIdentitySupportFactsQuery, Args: args})
		page := supplyChainImpactOracleQueryRows(t, ctx, database, active.ListCurrentContainerImageIdentitySupportFactsQuery, args)
		identity = append(identity, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			break
		}
		identityCursor = page[len(page)-1].FactID
	}
	result.Rows = append(append(append(result.Rows, core...), identity...), suppressions...)
	return result, statements
}

// sortedSupplyChainImpactFactIDs returns the fact IDs of a result, sorted.
func sortedSupplyChainImpactFactIDs(result supplyChainImpactOracleResult) []string {
	ids := make([]string, 0, len(result.Rows))
	for _, row := range result.Rows {
		ids = append(ids, row.FactID)
	}
	sort.Strings(ids)
	return ids
}

// supplyChainImpactPlanNode is the subset of an EXPLAIN JSON node the plan
// assertions and failure summaries read.
type supplyChainImpactPlanNode struct {
	NodeType      string                      `json:"Node Type"`
	IndexName     string                      `json:"Index Name"`
	Relation      string                      `json:"Relation Name"`
	IndexCond     string                      `json:"Index Cond"`
	Filter        string                      `json:"Filter"`
	ActualRows    float64                     `json:"Actual Rows"`
	ActualLoops   float64                     `json:"Actual Loops"`
	PlanRows      float64                     `json:"Plan Rows"`
	Rechecked     float64                     `json:"Rows Removed by Index Recheck"`
	SharedHit     int64                       `json:"Shared Hit Blocks"`
	SharedRead    int64                       `json:"Shared Read Blocks"`
	SharedDirtied int64                       `json:"Shared Dirtied Blocks"`
	SharedWritten int64                       `json:"Shared Written Blocks"`
	Plans         []supplyChainImpactPlanNode `json:"Plans"`
}

// supplyChainImpactPlanNodes flattens one EXPLAIN (FORMAT JSON) document.
func supplyChainImpactPlanNodes(t *testing.T, raw string) []supplyChainImpactPlanNode {
	t.Helper()
	var decoded []struct {
		Plan supplyChainImpactPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || len(decoded) != 1 {
		t.Fatalf("decode plan: count=%d err=%v", len(decoded), err)
	}
	var out []supplyChainImpactPlanNode
	var walk func(node supplyChainImpactPlanNode)
	walk = func(node supplyChainImpactPlanNode) {
		out = append(out, node)
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(decoded[0].Plan)
	return out
}

// supplyChainImpactPlanSummary renders one line per plan node.
func supplyChainImpactPlanSummary(t *testing.T, raw string) string {
	t.Helper()
	var lines []string
	for _, node := range supplyChainImpactPlanNodes(t, raw) {
		lines = append(lines, fmt.Sprintf("%s rel=%s idx=%s loops=%.0f rows=%.0f rechecked=%.0f buffers=%d cond=%.160s filter=%.160s",
			node.NodeType, node.Relation, node.IndexName, node.ActualLoops, node.ActualRows, node.Rechecked,
			node.SharedHit+node.SharedRead, node.IndexCond, node.Filter))
	}
	return strings.Join(lines, "\n")
}
