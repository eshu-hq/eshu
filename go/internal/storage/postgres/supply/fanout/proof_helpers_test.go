// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"errors"
	"fmt"
	"strings"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

func holderLooseIndexScanPlanViolation(plan string) string {
	if strings.Count(plan, "Recursive Union") < 2 {
		return "plan does not run both WITH RECURSIVE loose index scans (want 2 Recursive Union nodes)"
	}
	for _, idx := range []string{holderCveScopeGenIdx, holderAdvisoryScopeGenIdx} {
		if !strings.Contains(plan, "Index Only Scan using "+idx) {
			return fmt.Sprintf("plan does not run Index Only Scan using %s", idx)
		}
	}
	return ""
}

func isSupportsNotReady(err error) bool {
	var notReady *supplychaincore.SupplyChainImpactSupportsNotReadyError
	return errors.As(err, &notReady)
}

func holderKeyRangePlanViolation(plan string, open bool) string {
	for _, banned := range []string{"Seq Scan on " + holderSupportsTbl, holderSupportsTbl + "_pkey"} {
		if strings.Contains(plan, banned) {
			return fmt.Sprintf("plan reads %q", banned)
		}
	}
	if !strings.Contains(plan, holderTokensIdx) {
		return fmt.Sprintf("token arm does not read %s", holderTokensIdx)
	}
	tokenExpr := "eshu_sci_foreign_member_tokens_v4(fact_id, payload) &&"
	tokenKeyed := false
	for _, line := range strings.Split(plan, "\n") {
		cond := strings.TrimSpace(line)
		if strings.HasPrefix(cond, "Filter:") && strings.Contains(cond, tokenExpr) {
			return "token arm: the lookup expression is a heap filter, not an index condition"
		}
		if strings.HasPrefix(cond, "Index Cond:") && strings.Contains(cond, tokenExpr) {
			if strings.Contains(cond, "fact_id >=") || strings.Contains(cond, "fact_id <") {
				return "token arm: the Index Cond carries a fact_id bound the token arm must not have"
			}
			tokenKeyed = true
		}
	}
	if !tokenKeyed {
		return fmt.Sprintf("token arm: no Index Cond line holds %s", tokenExpr)
	}
	if !open {
		if strings.Contains(plan, "Recursive Union") {
			return "bounded token-only statement unexpectedly runs Recursive Union"
		}
		return ""
	}
	if strings.Count(plan, "Recursive Union") < 2 {
		return "open statement does not run both WITH RECURSIVE loose index scans (want 2 Recursive Union nodes)"
	}
	for _, idx := range []string{holderCveScopeGenIdx, holderAdvisoryScopeGenIdx} {
		if !strings.Contains(plan, "Index Only Scan using "+idx) {
			return fmt.Sprintf("open statement does not run Index Only Scan using %s", idx)
		}
	}
	return ""
}
