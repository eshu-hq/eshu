// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type ledgerWinnerEntry struct {
	sourceOrderKey string
	winningRow     json.RawMessage
}

type fakeGraphOwnerLedgerDB struct {
	mu      sync.Mutex
	winners map[string]ledgerWinnerEntry
}

func newFakeGraphOwnerLedgerDB() *fakeGraphOwnerLedgerDB {
	return &fakeGraphOwnerLedgerDB{winners: make(map[string]ledgerWinnerEntry)}
}

func (f *fakeGraphOwnerLedgerDB) Begin(context.Context) (db.Transaction, error) {
	return &fakeGraphOwnerTx{db: f}, nil
}

type fakeGraphOwnerTx struct {
	db      *fakeGraphOwnerLedgerDB
	pending map[string]ledgerWinnerEntry
}

type fakeExecResult int64

func (r fakeExecResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeExecResult) RowsAffected() (int64, error) { return int64(r), nil }

func (tx *fakeGraphOwnerTx) ensurePending() {
	if tx.pending == nil {
		tx.pending = make(map[string]ledgerWinnerEntry)
		tx.db.mu.Lock()
		for k, v := range tx.db.winners {
			tx.pending[k] = v
		}
		tx.db.mu.Unlock()
	}
}

func (tx *fakeGraphOwnerTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "pg_advisory_xact_lock") {
		return fakeExecResult(0), nil
	}
	if strings.Contains(query, "INSERT INTO graph_node_owner") {
		tx.ensurePending()
		for i := 0; i+3 < len(args); i += 4 {
			uid, _ := args[i].(string)
			orderKey, _ := args[i+1].(string)
			raw, _ := args[i+2].([]byte)
			cur, exists := tx.pending[uid]
			// Matches GraphNodeOwnerUpsertSuffix: only strictly greater orderKey updates winning_row.
			if !exists || orderKey > cur.sourceOrderKey {
				tx.pending[uid] = ledgerWinnerEntry{
					sourceOrderKey: orderKey,
					winningRow:     append(json.RawMessage(nil), raw...),
				}
			}
		}
		return fakeExecResult(len(args) / 4), nil
	}
	return fakeExecResult(0), nil
}

func (tx *fakeGraphOwnerTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	tx.ensurePending()
	if strings.Contains(query, "FROM graph_node_owner") && len(args) > 0 {
		uids, _ := args[0].([]string)
		var rows [][]string
		for _, uid := range uids {
			if cur, ok := tx.pending[uid]; ok {
				rows = append(rows, []string{uid, cur.sourceOrderKey})
			}
		}
		return &fakeLedgerRows{rows: rows}, nil
	}
	return &fakeLedgerRows{}, nil
}

func (tx *fakeGraphOwnerTx) Commit() error {
	if tx.pending != nil {
		tx.db.mu.Lock()
		tx.db.winners = tx.pending
		tx.db.mu.Unlock()
	}
	return nil
}

func (tx *fakeGraphOwnerTx) Rollback() error {
	tx.pending = nil
	return nil
}

type fakeLedgerRows struct {
	rows [][]string
	idx  int
}

func (r *fakeLedgerRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeLedgerRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		p := dest[i].(*string)
		*p = row[i]
	}
	return nil
}

func (r *fakeLedgerRows) Err() error   { return nil }
func (r *fakeLedgerRows) Close() error { return nil }

func TestHandlerSetsSourceOrderKeyAndAdvancesUnderCloudResourceGatedWriter(t *testing.T) {
	t.Parallel()

	const scopeID = "cloudflare:cf-order:global"
	zoneUID := cloudflareUID("cf-order", cloud.CloudflareZoneFactKind, "z-1")
	dnsUID := cloudflareUID("cf-order", cloud.CloudflareDNSRecordFactKind, "z-1/rec-1")
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	mkEnv := func(factID, genID, factKind string, obs time.Time, payload map[string]any) facts.Envelope {
		env := cfEnv(factID, scopeID, genID, factKind, payload)
		env.ObservedAt = obs
		return env
	}

	ledgerDB := newFakeGraphOwnerLedgerDB()
	store := ownerstore.NewGraphNodeOwnerStore()
	rawWriter := &recordingNodeWriter{}
	gatedWriter := &ownerStoreGatedNodeWriter{ledgerDB: ledgerDB, store: store, inner: rawWriter}
	graphWriter := &recordingCloudflareGraphWriter{}

	runGen := func(genID string, obs time.Time, zoneName, recTarget string) {
		envelopes := []facts.Envelope{
			mkEnv("f-zone-"+genID, genID, cloud.CloudflareZoneFactKind, obs, map[string]any{
				"account_id": "cf-order", "zone_id": "z-1", "zone_name": zoneName, "status": "active",
			}),
			mkEnv("f-dns-"+genID, genID, cloud.CloudflareDNSRecordFactKind, obs, map[string]any{
				"account_id": "cf-order", "zone_id": "z-1", "record_id": "rec-1",
				"record_name": "app.example.com", "normalized_record_name": "app.example.com",
				"record_type": "CNAME", "proxied": true, "target": recTarget, "normalized_target": recTarget,
			}),
		}
		h := Handler{
			FactLoader:   fakeFactLoader{envelopes: envelopes},
			OriginLookup: fakeOriginCandidateLookup{},
			NodeWriter:   gatedWriter,
			GraphWriter:  graphWriter,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-" + genID,
			Domain:       reducercontract.DomainCloudflareResourceMaterialization,
			ScopeID:      scopeID,
			GenerationID: genID,
		}); err != nil {
			t.Fatalf("Handle(%s) error = %v", genID, err)
		}
	}

	runGen("gen-1", t1, "v1.example.com", "v1.origin.example.net")
	for _, uid := range []string{zoneUID, dnsUID} {
		row := rawWriter.nodes[uid]
		if got, _ := row[payloadcore.SourceOrderKeyField].(string); got == "" {
			t.Fatalf("gen-1 node %q missing non-empty %q: %#v", uid, payloadcore.SourceOrderKeyField, row)
		}
		if _, leaked := row["_source_order_key"]; leaked {
			t.Fatalf("gen-1 node %q leaked internal _source_order_key", uid)
		}
	}

	runGen("gen-2", t2, "v2.example.com", "v2.origin.example.net")
	winner := ledgerDB.winners[zoneUID]
	if !strings.Contains(string(winner.winningRow), "v2.example.com") {
		t.Fatalf("gen-2 graph_node_owner.winning_row stayed frozen on gen-1: %s", string(winner.winningRow))
	}
	if rawWriter.nodes[zoneUID]["name"] != "v2.example.com" {
		t.Fatalf("gen-2 graph node name = %v, want v2.example.com", rawWriter.nodes[zoneUID]["name"])
	}
}

func TestHandlerEdgeRuleActionsAndHostScoping(t *testing.T) {
	t.Parallel()

	const (
		scopeID     = "cloudflare:cf-act:global"
		genID       = "gen-act"
		albARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/act"
		listenerARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/web/act/443"
		dnsHost     = "app.example.com"
	)
	dnsUID := cloudflareUID("cf-act", cloud.CloudflareDNSRecordFactKind, "z-1/rec-1")

	cases := []struct {
		name            string
		edgeRulePayload map[string]any
		headerValues    []string
		wantState       string
		wantRisk        bool
		wantReason      string
	}{
		{
			name: "action remove must not inject edge secret",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-rm", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "remove",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateBypassRisk,
			wantRisk:   true,
			wantReason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		},
		{
			name: "action delete must not inject edge secret",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-del", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "delete",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateBypassRisk,
			wantRisk:   true,
			wantReason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		},
		{
			name: "empty action must not inject edge secret",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-empty", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateBypassRisk,
			wantRisk:   true,
			wantReason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		},
		{
			name: "target_hostnames mismatch does not protect unmatched host",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-other", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "rewrite",
				"target_hostnames":      []any{"other.example.com"},
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateBypassRisk,
			wantRisk:   true,
			wantReason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		},
		{
			name: "target_hostnames exact match with rewrite fails closed to unknown under zero-secret ModifiedHeaderNames",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-host", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "rewrite",
				"target_hostnames":      []any{dnsHost},
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateUnknown,
			wantRisk:   false,
			wantReason: OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified,
		},
		{
			name: "action set fails closed to unknown under zero-secret ModifiedHeaderNames",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-set", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "set",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			wantState:  BypassStateUnknown,
			wantRisk:   false,
			wantReason: OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified,
		},
		{
			name: "guessable concrete ALB header value 1 fails closed to unknown rather than protected",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-guess-one", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "set",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			headerValues: []string{"1"},
			wantState:    BypassStateUnknown,
			wantRisk:     false,
			wantReason:   OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified,
		},
		{
			name: "guessable concrete ALB header value cloudflare fails closed to unknown rather than protected",
			edgeRulePayload: map[string]any{
				"account_id": "cf-act", "zone_id": "z-1", "rule_id": "r-guess-cf", "rule_family": "transform",
				"enabled": true, "phase": "http_request_late_transform", "action": "set",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
			headerValues: []string{"cloudflare"},
			wantState:    BypassStateUnknown,
			wantRisk:     false,
			wantReason:   OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified,
		},
	}

	buildCandidates := func(headerValues []string) []cloudflare.OriginCandidateFact {
		if len(headerValues) == 0 {
			headerValues = []string{"token-123"}
		}
		return []cloudflare.OriginCandidateFact{
			awsResourceFact("aws:111122223333:us-east-1:elbv2", "111122223333", "us-east-1", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
				"dns_name":        "web-alb.us-east-1.elb.amazonaws.com",
				"security_groups": []string{"sg-web"},
			}),
			awsSGRuleFact("sg-web", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
			awsListenerFact(albARN, listenerARN, 443, []map[string]any{{"type": "fixed-response"}}),
			awsListenerRuleFact(listenerARN, "1", false, []map[string]any{{"type": "forward"}}, []map[string]any{
				{"field": "http-header", "http_header_name": "X-Edge-Secret", "http_header_values": headerValues},
			}),
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graphWriter := &recordingCloudflareGraphWriter{}
			h := Handler{
				FactLoader: fakeFactLoader{envelopes: []facts.Envelope{
					cfEnv("f-rule", scopeID, genID, cloud.CloudflareEdgeRuleFactKind, tc.edgeRulePayload),
					cfEnv("f-dns", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
						"account_id": "cf-act", "zone_id": "z-1", "record_id": "rec-1",
						"record_name": dnsHost, "normalized_record_name": dnsHost,
						"record_type": "CNAME", "proxied": true,
						"target":            "web-alb.us-east-1.elb.amazonaws.com",
						"normalized_target": "web-alb.us-east-1.elb.amazonaws.com",
					}),
				}},
				OriginLookup: fakeOriginCandidateLookup{candidates: buildCandidates(tc.headerValues)},
				NodeWriter:   &recordingNodeWriter{},
				GraphWriter:  graphWriter,
			}
			if _, err := h.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "i-" + tc.name,
				Domain:       reducercontract.DomainCloudflareResourceMaterialization,
				ScopeID:      scopeID,
				GenerationID: genID,
			}); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			props := graphWriter.nodeProps[dnsUID]
			if props["origin_bypass_state"] != tc.wantState || props["origin_bypass_risk"] != tc.wantRisk || props["origin_bypass_reason"] != tc.wantReason {
				t.Fatalf("got state=%v risk=%v reason=%v, want %q / %v / %q",
					props["origin_bypass_state"], props["origin_bypass_risk"], props["origin_bypass_reason"],
					tc.wantState, tc.wantRisk, tc.wantReason)
			}
		})
	}
}

func TestHandlerSameGenerationRetryAndCompletionWakeRetractsStaleEdges(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "cloudflare:cf-retry:global"
		genID   = "gen-same"
		alb1ARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/alb-1/1"
		alb2ARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/alb-2/2"
	)
	dnsUID := cloudflareUID("cf-retry", cloud.CloudflareDNSRecordFactKind, "z-1/rec-1")

	alb1UID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_elbv2_load_balancer", alb1ARN)
	alb2UID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_elbv2_load_balancer", alb2ARN)

	envelopes := []facts.Envelope{
		cfEnv("f-dns", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-retry", "zone_id": "z-1", "record_id": "rec-1",
			"record_name": "app.example.com", "normalized_record_name": "app.example.com",
			"record_type": "CNAME", "proxied": true,
			"target": "origin.alb.us-east-1.elb.amazonaws.com", "normalized_target": "origin.alb.us-east-1.elb.amazonaws.com",
		}),
	}

	for _, tc := range []struct {
		name          string
		attemptCount  int
		requeueReason string
	}{
		{name: "attempt_retry", attemptCount: 2},
		{name: "completion_wake", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonCompletionWake)},
		{name: "cross_scope_replay", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonCrossScopeReplay)},
		{name: "admin_reopen", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonAdminReopen)},
		{name: "maintenance_reopen", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonMaintenanceReopen)},
		{name: "recovery_redrive", attemptCount: 1, requeueReason: string(telemetry.RequeueReasonRecoveryRedrive)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nodeWriter := &recordingNodeWriter{}
			graphWriter := &recordingCloudflareGraphWriter{}

			// Attempt 1 matches alb1.
			h1 := Handler{
				FactLoader: fakeFactLoader{envelopes: envelopes},
				OriginLookup: fakeOriginCandidateLookup{candidates: []cloudflare.OriginCandidateFact{
					awsResourceFact("aws:1:us-east-1:elbv2", "111122223333", "us-east-1", "aws_elbv2_load_balancer", alb1ARN, alb1ARN, map[string]any{
						"dns_name": "origin.alb.us-east-1.elb.amazonaws.com",
					}),
				}},
				NodeWriter:  nodeWriter,
				GraphWriter: graphWriter,
			}
			if _, err := h1.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "i-1",
				Domain:       reducercontract.DomainCloudflareResourceMaterialization,
				ScopeID:      scopeID,
				GenerationID: genID,
				AttemptCount: 1,
			}); err != nil {
				t.Fatalf("attempt 1 Handle() error = %v", err)
			}
			if len(graphWriter.edges) != 2 {
				t.Fatalf("attempt 1 edges = %d, want 2", len(graphWriter.edges))
			}

			// External AWS origin switched from alb1 to alb2 on same generation retry/wake.
			h2 := Handler{
				FactLoader: fakeFactLoader{envelopes: envelopes},
				OriginLookup: fakeOriginCandidateLookup{candidates: []cloudflare.OriginCandidateFact{
					awsResourceFact("aws:2:us-east-1:elbv2", "111122223333", "us-east-1", "aws_elbv2_load_balancer", alb2ARN, alb2ARN, map[string]any{
						"dns_name": "origin.alb.us-east-1.elb.amazonaws.com",
					}),
				}},
				NodeWriter:  nodeWriter,
				GraphWriter: graphWriter,
			}
			if _, err := h2.Handle(context.Background(), reducercontract.Intent{
				IntentID:      "i-2",
				Domain:        reducercontract.DomainCloudflareResourceMaterialization,
				ScopeID:       scopeID,
				GenerationID:  genID,
				AttemptCount:  tc.attemptCount,
				RequeueReason: tc.requeueReason,
			}); err != nil {
				t.Fatalf("attempt 2 Handle() error = %v", err)
			}

			if graphWriter.retractCount == 0 {
				t.Fatal("expected RetractCloudflareEdges to be called on same-generation refresh")
			}
			if _, staleFront := graphWriter.edges[edgeTriple{alb1UID, "FRONTED_BY", dnsUID}]; staleFront {
				t.Fatal("stale same-generation FRONTED_BY edge to alb1 survived")
			}
			if _, staleRoute := graphWriter.edges[edgeTriple{dnsUID, "ROUTES_TO", alb1UID}]; staleRoute {
				t.Fatal("stale same-generation ROUTES_TO edge to alb1 survived")
			}
			if _, ok := graphWriter.edges[edgeTriple{alb2UID, "FRONTED_BY", dnsUID}]; !ok {
				t.Fatalf("missing refreshed FRONTED_BY edge to alb2: %#v", graphWriter.edges)
			}
			if _, ok := graphWriter.edges[edgeTriple{dnsUID, "ROUTES_TO", alb2UID}]; !ok {
				t.Fatalf("missing refreshed ROUTES_TO edge to alb2: %#v", graphWriter.edges)
			}
		})
	}
}

func TestHandlerEC2FallbackNestedReferencedGroupAndIPv6AndProxiedTransition(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "cloudflare:cf-extra:global"
		elbID   = "classic-elb-1"
		gcpV6FR = "//compute.googleapis.com/projects/demo/global/forwardingRules/fr-v6"
	)
	dnsELBID := cloudflareUID("cf-extra", cloud.CloudflareDNSRecordFactKind, "z-1/rec-elb")
	dnsV6ID := cloudflareUID("cf-extra", cloud.CloudflareDNSRecordFactKind, "z-1/rec-v6")

	elbUID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_elb_load_balancer", elbID)
	gcpV6UID := payloadcore.CloudResourceUID("demo", "global", "compute.googleapis.com/ForwardingRule", gcpV6FR)

	candidates := []cloudflare.OriginCandidateFact{
		awsResourceFact("aws:111122223333:us-east-1:elb", "111122223333", "us-east-1", "aws_elb_load_balancer", elbID, "", map[string]any{
			"dns_name":        "classic-elb.us-east-1.elb.amazonaws.com",
			"security_groups": []string{"sg-elb"},
		}),
		// Nested EC2 fallback SG rule shape: attributes.referenced_group.group_id.
		awsResourceFact("aws:111122223333:us-east-1:ec2", "111122223333", "us-east-1", "aws_ec2_security_group_rule", "sgr-nested", "", map[string]any{
			"group_id":         "sg-elb",
			"is_egress":        false,
			"referenced_group": map[string]any{"group_id": "sg-internal-proxy"},
		}),
		// Generic candidate-matcher fixture: real production gcpcloud omits ip_address,
		// exercised separately by TestHandlerRealProductionGCPForwardingRuleWithoutIPAddressReturnsNoMatchingOrigin.
		gcpResourceFact("gcp:demo:global:compute", "demo", "global", "compute.googleapis.com/ForwardingRule", gcpV6FR, map[string]any{
			"ip_address": "2001:db8::10",
		}, nil),
	}

	graphWriter := &recordingCloudflareGraphWriter{}
	nodeWriter := &recordingNodeWriter{}

	gen1 := []facts.Envelope{
		cfEnv("f-elb", scopeID, "gen-1", cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-extra", "zone_id": "z-1", "record_id": "rec-elb",
			"record_name": "elb.example.com", "normalized_record_name": "elb.example.com",
			"record_type": "CNAME", "proxied": true,
			"target": "classic-elb.us-east-1.elb.amazonaws.com", "normalized_target": "classic-elb.us-east-1.elb.amazonaws.com",
		}),
		cfEnv("f-v6", scopeID, "gen-1", cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-extra", "zone_id": "z-1", "record_id": "rec-v6",
			"record_name": "v6.example.com", "normalized_record_name": "v6.example.com",
			"record_type": "AAAA", "proxied": true,
			"target": "2001:db8:0:0::10", "normalized_target": "2001:db8:0:0::10",
		}),
	}

	h1 := Handler{
		FactLoader:   fakeFactLoader{envelopes: gen1},
		OriginLookup: fakeOriginCandidateLookup{candidates: candidates},
		NodeWriter:   nodeWriter,
		GraphWriter:  graphWriter,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return false, nil
		},
	}
	if _, err := h1.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-g1", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeID, GenerationID: "gen-1",
	}); err != nil {
		t.Fatalf("gen-1 Handle() error = %v", err)
	}

	if got := graphWriter.nodeProps[dnsELBID]; got["matched_origin_uid"] != elbUID ||
		got["origin_bypass_state"] != BypassStateProtected ||
		got["origin_bypass_reason"] != OriginPostureReasonRestrictedCIDRs {
		t.Fatalf("classic ELB with nested referenced_group got %#v, want matched=%s protected/%s", got, elbUID, OriginPostureReasonRestrictedCIDRs)
	}
	if _, ok := graphWriter.edges[edgeTriple{gcpV6UID, "FRONTED_BY", dnsV6ID}]; !ok {
		t.Fatalf("missing IPv6 unique match edge to %s: %#v", gcpV6UID, graphWriter.edges)
	}

	// Gen-2 disables proxied on rec-elb; RetractStaleCloudflareEdges must remove gen-1 ELB edges.
	gen2 := []facts.Envelope{
		cfEnv("f-elb-2", scopeID, "gen-2", cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-extra", "zone_id": "z-1", "record_id": "rec-elb",
			"record_name": "elb.example.com", "normalized_record_name": "elb.example.com",
			"record_type": "CNAME", "proxied": false,
			"target": "classic-elb.us-east-1.elb.amazonaws.com", "normalized_target": "classic-elb.us-east-1.elb.amazonaws.com",
		}),
		cfEnv("f-v6-2", scopeID, "gen-2", cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-extra", "zone_id": "z-1", "record_id": "rec-v6",
			"record_name": "v6.example.com", "normalized_record_name": "v6.example.com",
			"record_type": "AAAA", "proxied": true,
			"target": "2001:db8:0:0::10", "normalized_target": "2001:db8:0:0::10",
		}),
	}
	h2 := Handler{
		FactLoader:   fakeFactLoader{envelopes: gen2},
		OriginLookup: fakeOriginCandidateLookup{candidates: candidates},
		NodeWriter:   nodeWriter,
		GraphWriter:  graphWriter,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return true, nil
		},
	}
	if _, err := h2.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-g2", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeID, GenerationID: "gen-2",
	}); err != nil {
		t.Fatalf("gen-2 Handle() error = %v", err)
	}
	if graphWriter.retractStaleCt == 0 {
		t.Fatal("expected RetractStaleCloudflareEdges on gen-2")
	}
	if _, stale := graphWriter.edges[edgeTriple{elbUID, "FRONTED_BY", dnsELBID}]; stale {
		t.Fatal("gen-1 ELB FRONTED_BY edge survived after proxied became false")
	}
	if _, ok := graphWriter.edges[edgeTriple{gcpV6UID, "FRONTED_BY", dnsV6ID}]; !ok {
		t.Fatal("expected gen-2 IPv6 edge to survive")
	}
}

type ownerStoreGatedNodeWriter struct {
	ledgerDB *fakeGraphOwnerLedgerDB
	store    ownerstore.GraphNodeOwnerStore
	inner    *recordingNodeWriter
}

func (w *ownerStoreGatedNodeWriter) WriteCloudResourceNodes(ctx context.Context, rows []map[string]any, evidenceSource string) error {
	entries := make([]ownerstore.GraphNodeOwnerEntry, 0, len(rows))
	for _, row := range rows {
		uid, _ := row["uid"].(string)
		key, _ := row[payloadcore.SourceOrderKeyField].(string)
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		entries = append(entries, ownerstore.GraphNodeOwnerEntry{
			UID:            uid,
			SourceOrderKey: key,
			WinningRow:     raw,
		})
	}
	tx, err := w.ledgerDB.Begin(ctx)
	if err != nil {
		return err
	}
	owned, _, err := w.store.ResolveOwnedUIDs(ctx, tx, entries, time.Now().UTC())
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if _, ok := owned[row["uid"].(string)]; ok {
			filtered = append(filtered, row)
		}
	}
	if err := w.inner.WriteCloudResourceNodes(ctx, filtered, evidenceSource); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type recordingCloudflareNodeRetracter struct {
	mu      sync.Mutex
	calls   [][]string
	sources []string
	err     error
}

func (r *recordingCloudflareNodeRetracter) RetractDeadCloudResourceNodes(_ context.Context, uids []string, evidenceSource string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, slices.Clone(uids))
	r.sources = append(r.sources, evidenceSource)
	if r.err != nil {
		return 0, r.err
	}
	return len(uids), nil
}

type genScopedFactLoader map[string][]facts.Envelope

func (g genScopedFactLoader) ListFacts(_ context.Context, _, genID string) ([]facts.Envelope, error) {
	return g[genID], nil
}

func TestHandlerNodeRetractionAcrossGenerationsAndAdmissionDeferral(t *testing.T) {
	t.Parallel()

	const scopeID = "cloudflare:cf-ret:global"
	zoneUID := cloudflareUID("cf-ret", cloud.CloudflareZoneFactKind, "z-1")
	tunUID := cloudflareUID("cf-ret", cloud.CloudflareZeroTrustTunnelFactKind, "tun-1")
	wafUID := cloudflareUID("cf-ret", cloud.CloudflareWAFRulesetFactKind, "waf-1")

	loader := genScopedFactLoader{
		"gen-1": {
			cfEnv("f-z1", scopeID, "gen-1", cloud.CloudflareZoneFactKind, map[string]any{
				"account_id": "cf-ret", "zone_id": "z-1", "zone_name": "example.com", "status": "active",
			}),
			cfEnv("f-t1", scopeID, "gen-1", cloud.CloudflareZeroTrustTunnelFactKind, map[string]any{
				"account_id": "cf-ret", "tunnel_id": "tun-1", "name": "tun", "status": "healthy",
			}),
			cfEnv("f-w1", scopeID, "gen-1", cloud.CloudflareWAFRulesetFactKind, map[string]any{
				"account_id": "cf-ret", "ruleset_id": "waf-1", "name": "waf", "kind": "managed", "phase": "http_request_firewall_managed", "enabled": true,
			}),
		},
		"gen-2": {
			cfEnv("f-z2", scopeID, "gen-2", cloud.CloudflareZoneFactKind, map[string]any{
				"account_id": "cf-ret", "zone_id": "z-1", "zone_name": "example.com", "status": "active",
			}),
		},
	}

	retracter := &recordingCloudflareNodeRetracter{}
	h := Handler{
		FactLoader:    loader,
		OriginLookup:  fakeOriginCandidateLookup{},
		NodeWriter:    &recordingNodeWriter{},
		GraphWriter:   &recordingCloudflareGraphWriter{},
		NodeRetracter: retracter,
		PriorGeneration: func(_ context.Context, _, genID string) (string, bool, error) {
			if genID == "gen-2" {
				return "gen-1", true, nil
			}
			return "", false, nil
		},
	}

	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-ret-2", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeID, GenerationID: "gen-2",
	})
	if err != nil {
		t.Fatalf("Handle(gen-2) error = %v", err)
	}
	if len(retracter.calls) != 1 || !slices.Equal(retracter.calls[0], []string{wafUID, tunUID}) {
		t.Fatalf("RetractDeadCloudResourceNodes calls = %#v, want [[%s %s]] (keeping %s)", retracter.calls, wafUID, tunUID, zoneUID)
	}
	if retracter.sources[0] != cloudflareEvidenceSource {
		t.Fatalf("evidenceSource = %q, want %q", retracter.sources[0], cloudflareEvidenceSource)
	}
	if !strings.Contains(res.EvidenceSummary, "retracted 2 dead node(s)") {
		t.Fatalf("EvidenceSummary = %q, want retracted count", res.EvidenceSummary)
	}

	h.NodeRetracter = &recordingCloudflareNodeRetracter{err: reducercontract.ErrCloudAdmissionUndrained}
	_, err = h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-ret-defer", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeID, GenerationID: "gen-2",
	})
	var classed interface {
		Retryable() bool
		FailureClass() string
	}
	if !errors.As(err, &classed) || !classed.Retryable() || classed.FailureClass() != reducercontract.CloudAdmissionNotReadyFailureClass {
		t.Fatalf("undrained retract err = %v, want retryable FailureClass=%q", err, reducercontract.CloudAdmissionNotReadyFailureClass)
	}
}

func TestHandlerTruncatedOriginEvidenceFailsClosedToUnknown(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "cloudflare:cf-trunc:global"
		genID   = "gen-trunc"
		albARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/web/trunc"
	)
	albUID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_elbv2_load_balancer", albARN)
	dnsUID := cloudflareUID("cf-trunc", cloud.CloudflareDNSRecordFactKind, "z-1/rec-1")

	envelopes := []facts.Envelope{
		cfEnv("f-dns", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-trunc", "zone_id": "z-1", "record_id": "rec-1",
			"record_name": "app.example.com", "normalized_record_name": "app.example.com",
			"record_type": "CNAME", "proxied": true,
			"target": "trunc-alb.us-east-1.elb.amazonaws.com", "normalized_target": "trunc-alb.us-east-1.elb.amazonaws.com",
		}),
	}
	candidates := []cloudflare.OriginCandidateFact{
		awsResourceFact("aws:111122223333:us-east-1:elbv2", "111122223333", "us-east-1", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
			"dns_name":        "trunc-alb.us-east-1.elb.amazonaws.com",
			"security_groups": []string{"sg-trunc"},
		}),
		awsSGRuleFact("sg-trunc", "ingress", "cidr_ipv4", "173.245.48.0/20", false),
	}

	t.Run("candidates_truncated_refuses_edges_and_matched_origin_uid", func(t *testing.T) {
		t.Parallel()
		graphWriter := &recordingCloudflareGraphWriter{}
		h := Handler{
			FactLoader: fakeFactLoader{envelopes: envelopes},
			OriginLookup: fakeOriginCandidateLookup{
				candidates:          candidates,
				candidatesTruncated: true,
			},
			NodeWriter:  &recordingNodeWriter{},
			GraphWriter: graphWriter,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-trunc-cand", Domain: reducercontract.DomainCloudflareResourceMaterialization,
			ScopeID: scopeID, GenerationID: genID,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		props := graphWriter.nodeProps[dnsUID]
		if props["origin_bypass_state"] != BypassStateUnknown || props["origin_bypass_risk"] != false || props["origin_bypass_reason"] != OriginPostureReasonOriginEvidenceTruncated {
			t.Fatalf("candidates truncated props = %#v, want unknown / false / %q", props, OriginPostureReasonOriginEvidenceTruncated)
		}
		if len(graphWriter.edges) != 0 || props["matched_origin_uid"] != "" {
			t.Fatalf("candidates truncated query must emit 0 edges and empty matched_origin_uid; got edges=%#v props=%#v", graphWriter.edges, props)
		}
	})

	t.Run("security_evidence_truncated_keeps_edges_but_fails_closed_bypass_posture", func(t *testing.T) {
		t.Parallel()
		graphWriter := &recordingCloudflareGraphWriter{}
		h := Handler{
			FactLoader: fakeFactLoader{envelopes: envelopes},
			OriginLookup: fakeOriginCandidateLookup{
				candidates:                candidates,
				securityEvidenceTruncated: true,
			},
			NodeWriter:  &recordingNodeWriter{},
			GraphWriter: graphWriter,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-trunc-sec", Domain: reducercontract.DomainCloudflareResourceMaterialization,
			ScopeID: scopeID, GenerationID: genID,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		props := graphWriter.nodeProps[dnsUID]
		if props["matched_origin_uid"] != albUID {
			t.Fatalf("security truncated matched_origin_uid = %#v, want %q", props["matched_origin_uid"], albUID)
		}
		if len(graphWriter.edges) != 2 {
			t.Fatalf("security truncated edges = %d, want 2 (origin uniqueness was proven)", len(graphWriter.edges))
		}
		if props["origin_bypass_state"] != BypassStateUnknown || props["origin_bypass_risk"] != false || props["origin_bypass_reason"] != OriginPostureReasonOriginEvidenceTruncated {
			t.Fatalf("security truncated props = %#v, want unknown / false / %q", props, OriginPostureReasonOriginEvidenceTruncated)
		}
	})
}

type staticCloudAdmissionLoader []reducercloudinventory.CloudInventoryRecord

func (s staticCloudAdmissionLoader) LoadCloudInventoryEvidence(context.Context, string, string) ([]reducercloudinventory.CloudInventoryRecord, error) {
	return s, nil
}

type captureCloudAdmissionWriter struct {
	writes []reducercloudinventory.CloudInventoryAdmissionWrite
}

func (c *captureCloudAdmissionWriter) WriteCloudInventoryAdmission(_ context.Context, write reducercloudinventory.CloudInventoryAdmissionWrite) (reducercloudinventory.CloudInventoryAdmissionWriteResult, error) {
	c.writes = append(c.writes, write)
	return reducercloudinventory.CloudInventoryAdmissionWriteResult{CanonicalWrites: len(write.Resources)}, nil
}

func TestHandlerCloudflareRetractionMatchesGlobalAdmissionLivenessKeyspace(t *testing.T) {
	t.Parallel()

	const (
		accountID     = "cf-shared"
		scopeA        = "cloudflare:" + accountID + ":global"
		scopeB        = "cloudflare:" + accountID + ":global:sibling"
		sharedRawID   = "cloudflare:" + accountID + ":global:cloudflare_zone:z-shared"
		deadRawID     = "cloudflare:" + accountID + ":global:cloudflare_zero_trust_tunnel:tun-dead"
		retainedRawID = "cloudflare:" + accountID + ":global:cloudflare_zone:z-kept"
	)

	// Sibling scope B admits the shared Cloudflare zone via CloudInventoryAdmissionHandler,
	// writing canonical "cloud_resource:<sha256>" into reducer_cloud_resource_identity.
	admWriter := &captureCloudAdmissionWriter{}
	admHandler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: staticCloudAdmissionLoader{
			{
				FactKind:     cloud.CloudflareZoneFactKind,
				Provider:     cloudinventory.ProviderCloudflare,
				AccountID:    accountID,
				ResourceType: cloud.CloudflareZoneFactKind,
				RawIdentity:  sharedRawID,
				SourceLayer:  reducercloudinventory.SourceLayerObserved,
			},
		},
		Writer: admWriter,
	}
	if _, err := admHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "adm-scope-b",
		Domain:       reducercontract.DomainCloudInventoryAdmission,
		ScopeID:      scopeB,
		GenerationID: "gen-b1",
	}); err != nil {
		t.Fatalf("admission Handle() error = %v", err)
	}
	admittedInScopeB := make(map[string]struct{})
	for _, w := range admWriter.writes {
		for _, res := range w.Resources {
			admittedInScopeB[res.CloudResourceUID] = struct{}{}
		}
	}

	// Scope A gen-1 had z-shared, tun-dead, and z-kept; gen-2 keeps only z-kept.
	nodeWriter := &recordingNodeWriter{}
	retracter := &recordingCloudflareNodeRetracter{}
	h := Handler{
		FactLoader: genScopedFactLoader{
			"gen-a1": {
				cfEnv("f-shared", scopeA, "gen-a1", cloud.CloudflareZoneFactKind, map[string]any{
					"account_id": accountID, "zone_id": "z-shared", "zone_name": "shared.example.com", "status": "active",
				}),
				cfEnv("f-dead", scopeA, "gen-a1", cloud.CloudflareZeroTrustTunnelFactKind, map[string]any{
					"account_id": accountID, "tunnel_id": "tun-dead", "name": "dead-tun", "status": "down",
				}),
				cfEnv("f-kept", scopeA, "gen-a1", cloud.CloudflareZoneFactKind, map[string]any{
					"account_id": accountID, "zone_id": "z-kept", "zone_name": "kept.example.com", "status": "active",
				}),
			},
			"gen-a2": {
				cfEnv("f-kept-2", scopeA, "gen-a2", cloud.CloudflareZoneFactKind, map[string]any{
					"account_id": accountID, "zone_id": "z-kept", "zone_name": "kept.example.com", "status": "active",
				}),
			},
		},
		OriginLookup:  fakeOriginCandidateLookup{},
		NodeWriter:    nodeWriter,
		GraphWriter:   &recordingCloudflareGraphWriter{},
		NodeRetracter: retracter,
		PriorGeneration: func(_ context.Context, _, genID string) (string, bool, error) {
			if genID == "gen-a2" {
				return "gen-a1", true, nil
			}
			return "", false, nil
		},
	}

	// Verify gen-a1 node UID for z-shared is in the exact canonical admission UID keyspace.
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-a1", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeA, GenerationID: "gen-a1",
	}); err != nil {
		t.Fatalf("Handle(gen-a1) error = %v", err)
	}
	sharedGraphUID := ""
	for uid, row := range nodeWriter.nodes {
		if row["resource_id"] == "z-shared" {
			sharedGraphUID = uid
			break
		}
	}
	if _, matchesAdmission := admittedInScopeB[sharedGraphUID]; !matchesAdmission {
		t.Fatalf("Cloudflare graph UID %q does not match CloudInventoryAdmission UIDs %#v; LiveAdmissionCloudUIDs would treat shared node as dead",
			sharedGraphUID, admittedInScopeB)
	}

	// Verify gen-a2 candidate set intersected against LiveAdmissionCloudUIDs retains shared node and deletes only dead node.
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-a2", Domain: reducercontract.DomainCloudflareResourceMaterialization, ScopeID: scopeA, GenerationID: "gen-a2",
	}); err != nil {
		t.Fatalf("Handle(gen-a2) error = %v", err)
	}
	if len(retracter.calls) != 1 || len(retracter.calls[0]) != 2 {
		t.Fatalf("retraction candidates = %#v, want [shared, dead]", retracter.calls)
	}
	var deleted []string
	for _, candidate := range retracter.calls[0] {
		if _, alive := admittedInScopeB[candidate]; !alive {
			deleted = append(deleted, candidate)
		}
	}
	wantDead := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, deadRawID).CloudResourceUID
	if !slices.Equal(deleted, []string{wantDead}) {
		t.Fatalf("deleted UIDs = %#v, want ONLY dead UID [%s] (retained UID %s, kept %s)", deleted, wantDead, sharedGraphUID, retainedRawID)
	}
}
