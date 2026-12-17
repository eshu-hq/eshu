// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// validatePassConfig rejects a partial store before the pass starts its span
// or reads the database. The caller checks DB, Beginner, and owed partitions
// first to retain the existing error precedence and wording.
func (s Store) validatePassConfig() error {
	if s.PhaseCommitted == nil {
		return errors.New("partition-scoped maintenance phase callback is required")
	}
	if s.Backfill.LoadTerraformRemoteState == nil {
		return backfill.ErrTerraformRemoteStateLoaderRequired
	}
	if s.Backfill.RecordReopenOwed != nil && s.ClearReopenOwed == nil {
		// An owed writer without its clear would leave every replayed
		// partition owed, and the whole pass would replay it again (#11728).
		return errors.New("partition-scoped maintenance owed clear callback is required when owed rows are recorded")
	}
	return s.validateReopenCollaborators()
}

// DefaultInboundBudgetBytes is the per-partition inbound byte budget the
// partition-scoped pass applies to its streaming anchor-scoped inbound fact
// load when the store does not override it (#9781, #12941). Each individual
// (scope_id, generation_id) partition is bounded to this byte cap (failing
// loudly with the offending partition named in ErrRelationshipFactLoadBudgetExceeded
// if one partition exceeds it) while widely-referenced shared repositories
// whose cumulative fleet-wide bytes exceed this figure still succeed. Database
// page fetches are additionally bounded by the per-page statement_timeout
// (300s) and cumulative page-fetch deadline (330s); per-partition visit work
// (evidence discovery and per-call ArgoCD config loads) runs under the caller's
// context without consuming that fetch budget. Zero (the zero Store) keeps the
// load unbounded for tests and the per-commit path, which never sets a budget.
const DefaultInboundBudgetBytes = 256 << 20

// validateReopenConfig checks the standalone reopen entrypoint. It needs no
// DB or phase callback: it uses only the supplied transaction beginner and
// reopen collaborators.
func (s Store) validateReopenConfig() error {
	if s.Backfill.Beginner == nil {
		return errors.New("transaction beginner is required for partition-scoped maintenance")
	}
	return s.validateReopenCollaborators()
}

// validateReopenCollaborators checks the reopen fields shared by both paths.
func (s Store) validateReopenCollaborators() error {
	if s.ClearReopenOwed != nil && s.FlagInFlightReplay == nil {
		// Clearing owed rows without flagging in-flight items drops the
		// replay of an item mid-run on the old evidence (#12724).
		return errors.New("partition-scoped maintenance in-flight replay callback is required when owed rows are cleared")
	}
	if s.GateReopen == nil {
		return errors.New("partition-scoped maintenance reopen gate callback is required")
	}
	if s.ReopenSucceeded == nil && s.ReopenSucceededBatch == nil {
		return errors.New("partition-scoped maintenance reopen callback is required")
	}
	for _, query := range []struct {
		name string
		text string
	}{
		{"deployment mapping", s.Queries.DeploymentMapping},
		{"code import repo edge", s.Queries.CodeImportRepoEdge},
		{"correlation", s.Queries.Correlation},
		{"deployable unit", s.Queries.DeployableUnit},
	} {
		if strings.TrimSpace(query.text) == "" {
			return fmt.Errorf("partition-scoped maintenance %s query is required", query.name)
		}
	}
	if len(s.CorrelationDomains) == 0 {
		return errors.New("partition-scoped maintenance correlation domains are required")
	}
	seen := make(map[string]struct{}, len(s.CorrelationDomains))
	for i, domain := range s.CorrelationDomains {
		name := strings.TrimSpace(domain)
		if name == "" {
			return fmt.Errorf("partition-scoped maintenance correlation domain %d is blank", i)
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("partition-scoped maintenance correlation domain %q is duplicated", name)
		}
		seen[name] = struct{}{}
	}
	return nil
}
