// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// statefulMemoryFindingStore simulates Neo4j node/edge storage for contention
// and lifecycle tests with thread-safe concurrent access.
type statefulMemoryFindingStore struct {
	mu    sync.Mutex
	nodes map[string]map[string]any
}

func newStatefulMemoryFindingStore() *statefulMemoryFindingStore {
	return &statefulMemoryFindingStore{
		nodes: make(map[string]map[string]any),
	}
}

func (s *statefulMemoryFindingStore) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return s.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (s *statefulMemoryFindingStore) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stmt := range stmts {
		switch stmt.Cypher {
		case NodeUpsertCypher:
			rows, _ := stmt.Parameters["rows"].([]map[string]any)
			for _, r := range rows {
				uid, _ := r["uid"].(string)
				if uid == "" {
					continue
				}
				cp := make(map[string]any, len(r))
				for k, v := range r {
					cp[k] = v
				}
				s.nodes[uid] = cp
			}
		case retractByUIDsCypher:
			uids, _ := stmt.Parameters["uids"].([]string)
			for _, uid := range uids {
				delete(s.nodes, uid)
			}
		}
	}
	return nil
}

func (s *statefulMemoryFindingStore) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	switch cypher {
	case lookupFindingsByUIDsCypher:
		uids, _ := params["uids"].([]string)
		for _, uid := range uids {
			if n, ok := s.nodes[uid]; ok {
				out = append(out, copyNodeRow(n))
			}
		}
	case lookupFindingsByScopeIDsCypher:
		scopeIDs, _ := params["scope_ids"].([]string)
		for _, n := range s.nodes {
			sid, _ := n["scope_id"].(string)
			if slices.Contains(scopeIDs, sid) {
				out = append(out, copyNodeRow(n))
			}
		}
	case lookupFindingsByAccountIDsCypher:
		acctIDs, _ := params["account_ids"].([]string)
		for _, n := range s.nodes {
			acct, _ := n["account_id"].(string)
			if slices.Contains(acctIDs, acct) {
				out = append(out, copyNodeRow(n))
			}
		}
	case lookupFindingsByContributingScopeIDsCypher:
		scopeIDs, _ := params["scope_ids"].([]string)
		for _, n := range s.nodes {
			sids, _ := n["scope_ids"].([]string)
			for _, sid := range sids {
				if slices.Contains(scopeIDs, sid) {
					out = append(out, copyNodeRow(n))
					break
				}
			}
		}
	}
	return out, nil
}

func copyNodeRow(in map[string]any) map[string]any {
	cp := make(map[string]any, len(in))
	for k, v := range in {
		cp[k] = v
	}
	return cp
}

// TestGraphWriterConcurrentCoalesceAndRetractNoLostContribution proves that
// concurrent cross-scope writes and retractions targeting shared dedup_key UIDs
// through a single GraphWriter do not race, deadlock, or drop surviving
// contributions.
func TestGraphWriterConcurrentCoalesceAndRetractNoLostContribution(t *testing.T) {
	t.Parallel()

	store := newStatefulMemoryFindingStore()
	writer := NewGraphWriter(store, store, 25)
	ctx := context.Background()

	const (
		accountID  = "123456789012"
		gdScope    = "aws:123456789012:us-east-1:guardduty"
		shScope    = "aws:123456789012:us-east-1:securityhub"
		findingCnt = 20
	)

	makeRows := func(scope, svc, gen string) []Row {
		rows := make([]Row, 0, findingCnt)
		for i := range findingCnt {
			uid := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:dk-%02d", accountID, i)
			rows = append(rows, Row{
				UID:           uid,
				Provider:      "aws",
				SourceService: svc,
				AccountID:     accountID,
				Region:        "us-east-1",
				FindingID:     fmt.Sprintf("%s-f-%02d", svc, i),
				DedupKey:      fmt.Sprintf("dk-%02d", i),
				FindingType:   "UnauthorizedAccess:EC2/SSHBruteForce",
				SeverityLabel: "HIGH",
				RecordState:   "ACTIVE",
				ScopeID:       scope,
				GenerationID:  gen,
			})
		}
		return rows
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for round := range 4 {
		gdGen := fmt.Sprintf("gen-gd-%d", round)
		shGen := fmt.Sprintf("gen-sh-%d", round)
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := writer.WriteCloudSecurityFindings(ctx, makeRows(gdScope, "guardduty", gdGen), gdScope, gdGen); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := writer.WriteCloudSecurityFindings(ctx, makeRows(shScope, "securityhub", shGen), shScope, shGen); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write error: %v", err)
	}

	// Verify every finding retains BOTH guardduty and securityhub contributions.
	for i := range findingCnt {
		uid := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:dk-%02d", accountID, i)
		node, ok := store.nodes[uid]
		if !ok {
			t.Fatalf("missing coalesced node %s", uid)
		}
		svcs, _ := node["source_services"].([]string)
		if !slices.Equal(svcs, []string{"guardduty", "securityhub"}) {
			t.Fatalf("node %s source_services = %v, want [guardduty securityhub] (lost contribution under contention)", uid, svcs)
		}
	}

	// Verify ListScopeSourceServices discovers existing source for vanished-source retract.
	gdSvcs, err := writer.ListScopeSourceServices(ctx, []string{gdScope}, []string{accountID})
	if err != nil {
		t.Fatalf("ListScopeSourceServices(gdScope) error = %v", err)
	}
	if !slices.Equal(gdSvcs, []string{"guardduty"}) {
		t.Fatalf("ListScopeSourceServices(gdScope) = %v, want [guardduty]", gdSvcs)
	}

	// Retract guardduty completely (0 active UIDs): nodes must downgrade to securityhub, never vanish.
	if err := writer.RetractSourceRecords(ctx, []string{gdScope}, []string{accountID}, "guardduty", "gen-gd-vanished", nil); err != nil {
		t.Fatalf("RetractSourceRecords(guardduty) error = %v", err)
	}
	for i := range findingCnt {
		uid := fmt.Sprintf("cloud_security_finding:aws:%s:us-east-1:dk-%02d", accountID, i)
		node, ok := store.nodes[uid]
		if !ok {
			t.Fatalf("node %s deleted despite surviving securityhub contribution", uid)
		}
		svcs, _ := node["source_services"].([]string)
		if !slices.Equal(svcs, []string{"securityhub"}) {
			t.Fatalf("node %s after gd retract source_services = %v, want [securityhub]", uid, svcs)
		}
	}

	// Retract securityhub completely: all nodes must be removed.
	if err := writer.RetractSourceRecords(ctx, []string{shScope}, []string{accountID}, "securityhub", "gen-sh-vanished", nil); err != nil {
		t.Fatalf("RetractSourceRecords(securityhub) error = %v", err)
	}
	if len(store.nodes) != 0 {
		var leftover []string
		for k := range store.nodes {
			leftover = append(leftover, k)
		}
		t.Fatalf("expected 0 nodes after both sources retracted, left %s", strings.Join(leftover, ","))
	}

	// Nil-reader writer falls back to the closed known service set so vanished
	// feeds still retract when operating without a read probe.
	nilReaderWriter := NewGraphWriter(store, nil, 10)
	fallbackSvcs, err := nilReaderWriter.ListScopeSourceServices(ctx, []string{gdScope}, []string{accountID})
	if err != nil {
		t.Fatalf("ListScopeSourceServices(nil reader) error = %v", err)
	}
	wantKnown := secfinding.KnownFindingSourceServices()
	if !slices.Equal(fallbackSvcs, wantKnown) {
		t.Fatalf("ListScopeSourceServices(nil reader) = %v, want %v", fallbackSvcs, wantKnown)
	}
}

func BenchmarkGraphWriterWriteAndCoalesceScaled(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprintf("findings_%d", n), func(b *testing.B) {
			store := newStatefulMemoryFindingStore()
			writer := NewGraphWriter(store, store, 100)
			ctx := context.Background()
			rows := make([]Row, 0, n)
			for i := range n {
				rows = append(rows, Row{
					UID:           fmt.Sprintf("cloud_security_finding:aws:123456789012:us-east-1:dk-%05d", i),
					Provider:      "aws",
					SourceService: "guardduty",
					AccountID:     "123456789012",
					Region:        "us-east-1",
					FindingID:     fmt.Sprintf("gd-%05d", i),
					DedupKey:      fmt.Sprintf("dk-%05d", i),
					FindingType:   "UnauthorizedAccess:EC2/SSHBruteForce",
					SeverityLabel: "HIGH",
					RecordState:   "ACTIVE",
					ScopeID:       "aws:123456789012:us-east-1:guardduty",
					GenerationID:  "gen-bench",
				})
			}
			b.ResetTimer()
			for b.Loop() {
				if err := writer.WriteCloudSecurityFindings(ctx, rows, "aws:123456789012:us-east-1:guardduty", "gen-bench"); err != nil {
					b.Fatalf("WriteCloudSecurityFindings: %v", err)
				}
			}
		})
	}
}
