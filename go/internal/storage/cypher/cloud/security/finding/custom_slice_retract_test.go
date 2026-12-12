// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducerfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	customSliceAccount = "123456789012"
	customSliceScope   = "aws:" + customSliceAccount + ":us-east-1:security"
	siblingSliceScope  = "aws:" + customSliceAccount + ":us-east-1:inspector2"
)

type sliceFactLoader []facts.Envelope

func (l sliceFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return l, nil
}

type sliceFindingStore struct {
	writes []cloudposture.FindingGenerationWrite
}

func (s *sliceFindingStore) ReplaceScopeGeneration(
	_ context.Context,
	write cloudposture.FindingGenerationWrite,
) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{}, nil
}

func sliceEnvelope(factID, factKind string, payload map[string]any) facts.Envelope {
	payload["account_id"] = customSliceAccount
	payload["region"] = "us-east-1"
	return facts.Envelope{
		FactID: factID, FactKind: factKind, SchemaVersion: "1.0.0",
		ScopeID: customSliceScope, GenerationID: "gen-2", Payload: payload,
	}
}

func deniedSliceWarning(service string) facts.Envelope {
	return sliceEnvelope("w-"+service, cloud.AWSWarningFactKind, map[string]any{
		"service_kind": service, "warning_kind": "loader_failed", "error_class": "access_denied",
	})
}

// orgAccountFact is a security fact that names no finding service. It keeps
// the generation from counting as empty without making anything retract.
func orgAccountFact() facts.Envelope {
	return sliceEnvelope("org-account", cloud.AWSResourceFactKind, map[string]any{
		"resource_type": "aws_organizations_account", "resource_id": customSliceAccount,
	})
}

// priorFinding is one prior-generation node as the candidate probe returns it.
// The first owner is the node's primary (scope_id, source_service).
func priorFinding(t *testing.T, uid string, owners ...[2]string) map[string]any {
	t.Helper()
	contribs := make(map[string]Contribution, len(owners))
	for _, owner := range owners {
		contribs[ContributionKey(owner[0], owner[1])] = Contribution{
			ScopeID: owner[0], SourceService: owner[1], GenerationID: "gen-1",
			Provider: "aws", AccountID: customSliceAccount, Region: "us-east-1",
			FindingID: uid, DedupKey: uid, FindingType: "SoftwareChecks",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
		}
	}
	return map[string]any{
		"uid": uid, "scope_id": owners[0][0], "source_service": owners[0][1],
		"generation_id": "gen-1", "source_contributions_json": mustContribJSON(t, contribs),
	}
}

// TestCustomSliceRetractsItsOwnServicesAndNoSiblingService runs the reducer
// with the production graph writer on a custom multi-service slice
// (eshu-hq/eshu#12530). Every service the slice's scope wrote and no longer
// reports retracts, whether it is warned or silent. A service only a sibling
// slice collects is never retracted, although the account-wide candidate probe
// returns its nodes, and neither is a sibling's node for a service that moved
// there from this slice. A warning counts as coverage on its own: beside a fact
// that names no finding service, the slice retracts only when it is present.
func TestCustomSliceRetractsItsOwnServicesAndNoSiblingService(t *testing.T) {
	t.Parallel()

	const (
		staleGuardDuty   = "stale-guardduty"
		staleSecurityHub = "stale-securityhub"
		staleConfig      = "stale-config"
		siblingOnly      = "sibling-inspector2"
		siblingMoved     = "sibling-config-moved"
		shared           = "shared-securityhub-inspector2"
	)

	liveGuardDuty := sliceEnvelope("gd-live", cloud.SecurityFindingFactKind, map[string]any{
		"provider": "aws", "source_service": "guardduty", "finding_id": "gd-live",
		"dedup_key": "gd-live", "finding_type": "Recon:EC2/Portscan",
		"severity_label": "HIGH", "record_state": "ACTIVE",
	})

	for _, tt := range []struct {
		name      string
		envelopes sliceFactLoader
		wantRows  int
		wantKeep  bool // nothing retracts, rewrites, or prunes
	}{
		{
			name:      "one finding, one warned service, one silent service",
			envelopes: sliceFactLoader{liveGuardDuty, deniedSliceWarning("securityhub")},
			wantRows:  1,
		},
		{
			name:      "a warning is the only finding-service evidence",
			envelopes: sliceFactLoader{orgAccountFact(), deniedSliceWarning("securityhub")},
		},
		{
			name:      "no finding-service evidence without the warning",
			envelopes: sliceFactLoader{orgAccountFact()},
			wantKeep:  true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			own := []map[string]any{
				priorFinding(t, staleGuardDuty, [2]string{customSliceScope, "guardduty"}),
				priorFinding(t, staleSecurityHub, [2]string{customSliceScope, "securityhub"}),
				priorFinding(t, staleConfig, [2]string{customSliceScope, "config"}),
			}
			account := append(
				slices.Clone(own),
				priorFinding(t, siblingOnly, [2]string{siblingSliceScope, "inspector2"}),
				priorFinding(t, siblingMoved, [2]string{siblingSliceScope, "config"}),
				priorFinding(
					t, shared,
					[2]string{siblingSliceScope, "inspector2"},
					[2]string{customSliceScope, "securityhub"},
				),
			)
			reader := &stubReader{results: map[string][]map[string]any{
				"f.scope_id IN $scope_ids":     own,
				"f.account_id IN $account_ids": account,
			}}
			exec := &recordingExecutor{}
			writer := NewGraphWriter(exec, reader, 10)
			listed, err := writer.ListScopeSourceServices(
				context.Background(), []string{customSliceScope}, []string{customSliceAccount},
			)
			if err != nil {
				t.Fatalf("ListScopeSourceServices() error = %v", err)
			}
			if want := []string{"config", "guardduty", "securityhub"}; !slices.Equal(listed, want) {
				t.Fatalf("ListScopeSourceServices() = %v, want %v", listed, want)
			}
			store := &sliceFindingStore{}
			handler := reducerfinding.Handler{
				FactLoader:   tt.envelopes,
				GraphWriter:  writer,
				FindingStore: store,
			}

			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "intent-custom-slice", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
				ScopeID: customSliceScope, GenerationID: "gen-2",
			}); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}

			statements := slices.Clone(exec.execCalls)
			for _, group := range exec.groupCalls {
				statements = append(statements, group...)
			}
			if tt.wantKeep {
				if len(statements) != 0 || len(store.writes) != 0 {
					t.Fatalf("statements = %+v, store writes = %+v, want none", statements, store.writes)
				}
				return
			}
			deleted := map[string]bool{}
			var sharedRow map[string]any
			for _, stmt := range statements {
				if scopes, ok := stmt.Parameters["scope_ids"].([]string); ok &&
					!slices.Equal(scopes, []string{customSliceScope}) {
					t.Fatalf("statement scope_ids = %v, want only %s:\n%s", scopes, customSliceScope, stmt.Cypher)
				}
				uids, _ := stmt.Parameters["uids"].([]string)
				if slices.Contains(uids, siblingOnly) || slices.Contains(uids, siblingMoved) {
					t.Fatalf("statement touches a sibling-only node:\n%s", stmt.Cypher)
				}
				if stmt.Cypher == retractByUIDsCypher {
					for _, uid := range uids {
						deleted[uid] = true
					}
				}
				rows, _ := stmt.Parameters["rows"].([]map[string]any)
				for _, row := range rows {
					if row["uid"] == siblingOnly || row["uid"] == siblingMoved {
						t.Fatalf("statement rewrites a sibling-only node:\n%s", stmt.Cypher)
					}
					if _, ok := row["source_services"]; ok && row["uid"] == shared {
						sharedRow = row
					}
				}
			}
			for _, uid := range []string{staleGuardDuty, staleSecurityHub, staleConfig} {
				if !deleted[uid] {
					t.Errorf("stale node %s was not deleted; deleted = %v", uid, deleted)
				}
			}
			if deleted[shared] {
				t.Fatalf("deleted a node the sibling slice still contributes to: %v", deleted)
			}
			services, _ := sharedRow["source_services"].([]string)
			if !slices.Equal(services, []string{"inspector2"}) {
				t.Fatalf("shared node source_services = %v, want [inspector2]", services)
			}
			scopes, _ := sharedRow["scope_ids"].([]string)
			if sharedRow["scope_id"] != siblingSliceScope || !slices.Equal(scopes, []string{siblingSliceScope}) {
				t.Fatalf("shared node scope_id = %v, scope_ids = %v, want only %s",
					sharedRow["scope_id"], scopes, siblingSliceScope)
			}

			// A nil prune list prunes every stale row of this scope ID only.
			if len(store.writes) != 1 {
				t.Fatalf("finding store writes = %d, want 1", len(store.writes))
			}
			write := store.writes[0]
			if write.ScopeID != customSliceScope || !write.Complete ||
				write.PruneSourceServices != nil || len(write.Rows) != tt.wantRows {
				t.Fatalf("finding store write = %+v, want a complete whole-scope prune of %s with %d rows",
					write, customSliceScope, tt.wantRows)
			}
		})
	}
}
