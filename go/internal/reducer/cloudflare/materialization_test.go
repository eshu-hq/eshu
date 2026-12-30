// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeFactLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (f fakeFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.envelopes, nil
}

func (f fakeFactLoader) LoadFactsByScopeGeneration(
	_ context.Context,
	_ string,
	_ string,
	factKinds []string,
) ([]facts.Envelope, error) {
	if f.err != nil {
		return nil, f.err
	}
	allowed := make(map[string]struct{}, len(factKinds))
	for _, k := range factKinds {
		allowed[k] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.envelopes {
		if _, ok := allowed[env.FactKind]; ok {
			out = append(out, env)
		}
	}
	return out, nil
}

type fakeOriginCandidateLookup struct {
	candidates                []cloudflare.OriginCandidateFact
	truncated                 bool
	candidatesTruncated       bool
	securityEvidenceTruncated bool
	err                       error
}

func (f fakeOriginCandidateLookup) LoadOriginCandidates(_ context.Context) (cloudflare.OriginCandidateSet, error) {
	return cloudflare.OriginCandidateSet{
		Facts:                     cloudflare.NewOriginCandidateFacts(f.candidates...),
		Truncated:                 f.truncated || f.candidatesTruncated || f.securityEvidenceTruncated,
		CandidatesTruncated:       f.candidatesTruncated,
		SecurityEvidenceTruncated: f.securityEvidenceTruncated,
	}, f.err
}

type recordingNodeWriter struct {
	mu    sync.Mutex
	calls int
	nodes map[string]map[string]any
}

func (w *recordingNodeWriter) WriteCloudResourceNodes(_ context.Context, rows []map[string]any, evidenceSource string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	if w.nodes == nil {
		w.nodes = make(map[string]map[string]any)
	}
	for _, r := range rows {
		cp := maps.Clone(r)
		cp["evidence_source"] = evidenceSource
		w.nodes[r["uid"].(string)] = cp
	}
	return nil
}

type edgeTriple struct {
	source string
	rel    string
	target string
}

type recordingCloudflareGraphWriter struct {
	mu             sync.Mutex
	nodeProps      map[string]map[string]any
	edges          map[edgeTriple]map[string]any
	retractCount   int
	retractStaleCt int
}

func (w *recordingCloudflareGraphWriter) WriteCloudflareNodeProperties(
	_ context.Context,
	nodes []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.nodeProps == nil {
		w.nodeProps = make(map[string]map[string]any)
	}
	for _, n := range nodes {
		cp := maps.Clone(n)
		cp["scope_id"] = scopeID
		cp["generation_id"] = generationID
		cp["evidence_source"] = evidenceSource
		w.nodeProps[n["uid"].(string)] = cp
	}
	return nil
}

func (w *recordingCloudflareGraphWriter) WriteCloudflareEdges(
	_ context.Context,
	edges []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.edges == nil {
		w.edges = make(map[edgeTriple]map[string]any)
	}
	for _, e := range edges {
		k := edgeTriple{
			source: e["source_uid"].(string),
			rel:    e["relationship_type"].(string),
			target: e["target_uid"].(string),
		}
		cp := maps.Clone(e)
		cp["scope_id"] = scopeID
		cp["generation_id"] = generationID
		cp["evidence_source"] = evidenceSource
		w.edges[k] = cp
	}
	return nil
}

func (w *recordingCloudflareGraphWriter) RetractCloudflareEdges(_ context.Context, _ []string, _ string, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.retractCount++
	w.edges = make(map[edgeTriple]map[string]any)
	return nil
}

func (w *recordingCloudflareGraphWriter) RetractStaleCloudflareEdges(_ context.Context, _ string, generationID, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.retractStaleCt++
	for k, e := range w.edges {
		if e["generation_id"] != generationID {
			delete(w.edges, k)
		}
	}
	return nil
}

func TestHandlerAllEightKindsCorrelationAmbiguityAndConcurrency(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "cloudflare:cf-1:global:cloudflare"
		genID   = "gen-1"
	)

	albARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/edge-alb/abc"
	listenerARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/edge-alb/abc/443"
	cfDistARN := "arn:aws:cloudfront::111122223333:distribution/EDFDVBD632BHDS5"
	gcpFRName := "//compute.googleapis.com/projects/demo/global/forwardingRules/fr-edge"

	envelopes := []facts.Envelope{
		cfEnv("f-zone", scopeID, genID, cloud.CloudflareZoneFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "zone_name": "example.com", "status": "active",
		}),
		cfEnv("f-waf", scopeID, genID, cloud.CloudflareWAFRulesetFactKind, map[string]any{
			"account_id": "cf-1", "ruleset_id": "waf-1", "name": "Managed", "kind": "managed", "phase": "http_request_firewall_managed", "enabled": true,
		}),
		cfEnv("f-tun", scopeID, genID, cloud.CloudflareZeroTrustTunnelFactKind, map[string]any{
			"account_id": "cf-1", "tunnel_id": "tun-1", "name": "edge-tun", "status": "healthy",
		}),
		cfEnv("f-edge-rule", scopeID, genID, cloud.CloudflareEdgeRuleFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "rule_id": "rule-1", "rule_family": "transform", "enabled": true,
			"phase": "http_request_late_transform", "action": "rewrite", "modified_header_names": []any{"X-Edge-Secret"},
		}),
		cfEnv("f-access", scopeID, genID, cloud.CloudflareAccessAppFactKind, map[string]any{
			"account_id": "cf-1", "app_id": "app-1", "name": "Portal", "app_type": "self_hosted",
			"domain": "portal.example.com", "self_hosted_domains": []string{"portal.example.com", "admin.example.com"},
			"session_duration": "24h", "policy_count": 2, "service_auth_enabled": true,
		}),
		cfEnv("f-logpush", scopeID, genID, cloud.CloudflareLogpushJobFactKind, map[string]any{
			"account_id": "cf-1", "job_id": "job-1", "name": "edge-http", "dataset": "http_requests",
			"enabled": true, "destination_scheme": "s3", "zone_id": "z-1", "frequency": "high",
		}),
		cfEnv("f-warn", scopeID, genID, cloud.CloudflareCollectionWarningFactKind, map[string]any{
			"account_id": "cf-1", "warning_kind": "partial", "outcome": "quota_limited",
		}),
		// Proxied CNAME matching AWS ALB via dualstack prefix removal + bypass risk (internet SG without edge header).
		cfEnv("f-dns-alb", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-alb",
			"record_name": "app.example.com", "normalized_record_name": "app.example.com",
			"record_type": "CNAME", "proxied": true,
			"target": "DualStack.edge-alb-123.us-east-1.elb.amazonaws.com.", "normalized_target": "dualstack.edge-alb-123.us-east-1.elb.amazonaws.com",
		}),
		// Proxied CNAME matching AWS CloudFront alias.
		cfEnv("f-dns-cf", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-cf",
			"record_name": "cdn.example.com", "normalized_record_name": "cdn.example.com",
			"record_type": "CNAME", "proxied": true,
			"target": "origin-cdn.internal", "normalized_target": "origin-cdn.internal",
		}),
		// Proxied A record uniquely matching GCP ForwardingRule IP.
		cfEnv("f-dns-gcp", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-gcp",
			"record_name": "gcp.example.com", "normalized_record_name": "gcp.example.com",
			"record_type": "A", "proxied": true,
			"target": "34.120.10.5", "normalized_target": "34.120.10.5",
		}),
		// Ambiguous shared IP across two GCP ForwardingRules: MUST emit ZERO edges.
		cfEnv("f-dns-ambig", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-ambig",
			"record_name": "ambig.example.com", "normalized_record_name": "ambig.example.com",
			"record_type": "A", "proxied": true,
			"target": "198.51.100.77", "normalized_target": "198.51.100.77",
		}),
		// Unproxied DNS record: MUST emit NO FRONTED_BY or origin ROUTES_TO edge even if hostname matches.
		cfEnv("f-dns-unproxied", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-unproxied",
			"record_name": "direct.example.com", "normalized_record_name": "direct.example.com",
			"record_type": "CNAME", "proxied": false,
			"target": "edge-alb-123.us-east-1.elb.amazonaws.com", "normalized_target": "edge-alb-123.us-east-1.elb.amazonaws.com",
		}),
		// Redacted proxied DNS record: MUST emit NO FRONTED_BY edge.
		cfEnv("f-dns-redacted", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
			"account_id": "cf-1", "zone_id": "z-1", "record_id": "rec-redacted",
			"record_name": "secret.example.com", "normalized_record_name": "secret.example.com",
			"record_type": "CNAME", "proxied": true, "target_redacted": true,
		}),
	}

	candidates := []cloudflare.OriginCandidateFact{
		awsResourceFact("aws:111122223333:us-east-1:elbv2", "111122223333", "us-east-1", "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
			"dns_name":        "edge-alb-123.us-east-1.elb.amazonaws.com",
			"security_groups": []string{"sg-alb"},
		}),
		awsSGRuleFact("sg-alb", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
		awsListenerFact(albARN, listenerARN, 443, []map[string]any{{"type": "forward", "target_group_arn": "tg-1"}}),
		awsResourceFact("aws:111122223333:us-east-1:cloudfront", "111122223333", "us-east-1", "aws_cloudfront_distribution", cfDistARN, cfDistARN, map[string]any{
			"domain_name": "d111111abcdef8.cloudfront.net",
			"aliases":     []string{"origin-cdn.internal"},
		}),
		// Explicit IP fixtures exercise the generic origin candidate matcher if a
		// future collector emits non-redacted GCP endpoints; real production
		// gcpcloud/extractor_forwarding_rule.go intentionally omits ip_address.
		gcpResourceFact("gcp:demo:global:compute", "demo", "global", "compute.googleapis.com/ForwardingRule", gcpFRName, map[string]any{
			"ip_address": "34.120.10.5",
		}, nil),
		gcpResourceFact("gcp:demo:global:compute", "demo", "global", "compute.googleapis.com/GlobalForwardingRule", "//compute.googleapis.com/projects/demo/global/forwardingRules/fr-shared-1", map[string]any{
			"ip_address": "198.51.100.77",
		}, nil),
		gcpResourceFact("gcp:demo:global:compute", "demo", "global", "compute.googleapis.com/GlobalForwardingRule", "//compute.googleapis.com/projects/demo/global/forwardingRules/fr-shared-2", map[string]any{
			"ip_address": "198.51.100.77",
		}, nil),
	}

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	nodeWriter := &recordingNodeWriter{}
	graphWriter := &recordingCloudflareGraphWriter{}
	var phaseCalls int
	phasePub := &phasePublisherStub{fn: func() { phaseCalls++ }}
	h := Handler{
		FactLoader:     fakeFactLoader{envelopes: envelopes},
		OriginLookup:   fakeOriginCandidateLookup{candidates: candidates},
		NodeWriter:     nodeWriter,
		GraphWriter:    graphWriter,
		PhasePublisher: phasePub,
		Instruments:    inst,
	}

	// Run concurrently across 2 workers to assert convergence/idempotency.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, runErr := h.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-cf-1",
				Domain:       reducercontract.DomainCloudflareResourceMaterialization,
				ScopeID:      scopeID,
				GenerationID: genID,
			})
			errs <- runErr
		}()
	}
	wg.Wait()
	close(errs)
	for runErr := range errs {
		if runErr != nil {
			t.Fatalf("Handle() error = %v", runErr)
		}
	}

	// 1 zone + 6 dns records + 1 waf ruleset + 1 tunnel + 1 access app + 1 logpush job = 11 CloudResource nodes.
	if len(nodeWriter.nodes) != 11 {
		t.Fatalf("len(nodeWriter.nodes) = %d, want 11: %v", len(nodeWriter.nodes), slices.Collect(maps.Keys(nodeWriter.nodes)))
	}
	accessUID := cloudflareUID("cf-1", cloud.CloudflareAccessAppFactKind, "app-1")
	accessNode, ok := nodeWriter.nodes[accessUID]
	if !ok {
		t.Fatalf("missing materialized access app CloudResource node %s", accessUID)
	}
	if accessNode["name"] != "Portal" || accessNode["state"] != "self_hosted" ||
		accessNode["service_kind"] != "access" || accessNode["source_order_key"] == "" {
		t.Fatalf("unexpected access app node metadata: %#v", accessNode)
	}
	for _, unpersistedKey := range []string{
		"app_type", "domain", "self_hosted_domains", "session_duration",
		"allowed_idp_count", "policy_count", "service_auth_enabled", "auto_redirect_to_identity",
	} {
		if _, exists := accessNode[unpersistedKey]; exists {
			t.Fatalf("accessAppNodeRow emitted unpersisted CloudResource key %q", unpersistedKey)
		}
	}
	logpushUID := cloudflareUID("cf-1", cloud.CloudflareLogpushJobFactKind, "job-1")
	logpushNode, ok := nodeWriter.nodes[logpushUID]
	if !ok {
		t.Fatalf("missing materialized logpush job CloudResource node %s", logpushUID)
	}
	if logpushNode["name"] != "edge-http" || logpushNode["state"] != "enabled" ||
		logpushNode["service_kind"] != "logpush" || logpushNode["source_order_key"] == "" {
		t.Fatalf("unexpected logpush job node metadata: %#v", logpushNode)
	}
	for _, unpersistedKey := range []string{
		"dataset", "destination_scheme", "destination_kind", "enabled",
		"zone_id", "zone_name", "frequency", "kind",
	} {
		if _, exists := logpushNode[unpersistedKey]; exists {
			t.Fatalf("logpushJobNodeRow emitted unpersisted CloudResource key %q", unpersistedKey)
		}
	}

	albUID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_elbv2_load_balancer", albARN)
	cfDistUID := payloadcore.CloudResourceUID("111122223333", "us-east-1", "aws_cloudfront_distribution", cfDistARN)
	gcpUID := payloadcore.CloudResourceUID("demo", "global", "compute.googleapis.com/ForwardingRule", gcpFRName)
	dnsALBUID := cloudflareUID("cf-1", cloud.CloudflareDNSRecordFactKind, "z-1/rec-alb")
	dnsCFUID := cloudflareUID("cf-1", cloud.CloudflareDNSRecordFactKind, "z-1/rec-cf")
	dnsGCPUID := cloudflareUID("cf-1", cloud.CloudflareDNSRecordFactKind, "z-1/rec-gcp")
	dnsAmbigUID := cloudflareUID("cf-1", cloud.CloudflareDNSRecordFactKind, "z-1/rec-ambig")
	dnsUnproxiedUID := cloudflareUID("cf-1", cloud.CloudflareDNSRecordFactKind, "z-1/rec-unproxied")

	// 3 matched records * 2 edges (FRONTED_BY + ROUTES_TO) = 6 edges.
	if len(graphWriter.edges) != 6 {
		t.Fatalf("len(graphWriter.edges) = %d, want 6: %#v", len(graphWriter.edges), graphWriter.edges)
	}
	for _, wantEdge := range []edgeTriple{
		{albUID, "FRONTED_BY", dnsALBUID},
		{dnsALBUID, "ROUTES_TO", albUID},
		{cfDistUID, "FRONTED_BY", dnsCFUID},
		{dnsCFUID, "ROUTES_TO", cfDistUID},
		{gcpUID, "FRONTED_BY", dnsGCPUID},
		{dnsGCPUID, "ROUTES_TO", gcpUID},
	} {
		if _, ok := graphWriter.edges[wantEdge]; !ok {
			t.Fatalf("missing expected edge %+v", wantEdge)
		}
	}

	// Verify origin bypass properties on dnsALBUID.
	albProps := graphWriter.nodeProps[dnsALBUID]
	if albProps["provider"] != "cloudflare" || albProps["proxied"] != true ||
		albProps["origin_bypass_state"] != BypassStateBypassRisk ||
		albProps["origin_bypass_risk"] != true ||
		albProps["origin_bypass_reason"] != OriginPostureReasonInternetSGWithoutEdgeHeader ||
		albProps["matched_origin_uid"] != albUID {
		t.Fatalf("unexpected ALB DNS node props: %#v", albProps)
	}
	if ambigProps := graphWriter.nodeProps[dnsAmbigUID]; ambigProps["matched_origin_uid"] != "" || ambigProps["origin_bypass_reason"] != ReasonAmbiguousOriginMatch {
		t.Fatalf("ambiguous record must refuse origin match cleanly: %#v", ambigProps)
	}
	if unproxProps := graphWriter.nodeProps[dnsUnproxiedUID]; unproxProps["proxied"] != false || unproxProps["matched_origin_uid"] != "" {
		t.Fatalf("unproxied record must carry proxied=false and empty matched_origin_uid: %#v", unproxProps)
	}
	if phaseCalls == 0 {
		t.Fatal("expected gpphase publisher to be called")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if !hasMetricName(rm, "eshu_dp_cloudflare_matched_origins_total") ||
		!hasMetricName(rm, "eshu_dp_cloudflare_unresolved_origin_targets_total") ||
		!hasMetricName(rm, "eshu_dp_cloudflare_origin_bypass_findings_total") {
		t.Fatalf("missing expected cloudflare OTel metrics in %#v", rm.ScopeMetrics)
	}
}

func TestHandlerRealProductionGCPForwardingRuleWithoutIPAddressReturnsNoMatchingOrigin(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "cloudflare:cf-gcp-real:global"
		genID   = "gen-gcp-real"
	)
	dnsUID := cloudflareUID("cf-gcp-real", cloud.CloudflareDNSRecordFactKind, "z-1/rec-gcp-real")

	graphWriter := &recordingCloudflareGraphWriter{}
	h := Handler{
		FactLoader: fakeFactLoader{envelopes: []facts.Envelope{
			cfEnv("f-gcp-rec", scopeID, genID, cloud.CloudflareDNSRecordFactKind, map[string]any{
				"account_id": "cf-gcp-real", "zone_id": "z-1", "record_id": "rec-gcp-real",
				"record_name": "edge.example.com", "normalized_record_name": "edge.example.com",
				"record_type": "A", "proxied": true,
				"target": "34.120.10.5", "normalized_target": "34.120.10.5",
			}),
		}},
		// Matches the real satellite GCP forwarding-rule extractor shape: no ip_address key.
		OriginLookup: fakeOriginCandidateLookup{candidates: []cloudflare.OriginCandidateFact{
			gcpResourceFact("gcp:demo:global:compute", "demo", "global", "compute.googleapis.com/ForwardingRule",
				"//compute.googleapis.com/projects/demo/global/forwardingRules/fr-prod",
				map[string]any{
					"region":                "global",
					"load_balancing_scheme": "EXTERNAL",
					"ip_protocol":           "TCP",
					"port_range":            "443",
					"network_tier":          "PREMIUM",
				}, nil),
		}},
		NodeWriter:  &recordingNodeWriter{},
		GraphWriter: graphWriter,
	}

	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-gcp-real", Domain: reducercontract.DomainCloudflareResourceMaterialization,
		ScopeID: scopeID, GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(graphWriter.edges) != 0 {
		t.Fatalf("expected 0 edges when GCP ForwardingRule omits ip_address, got %#v", graphWriter.edges)
	}
	props := graphWriter.nodeProps[dnsUID]
	if props["matched_origin_uid"] != "" || props["origin_bypass_state"] != BypassStateUnknown || props["origin_bypass_reason"] != ReasonNoMatchingOrigin {
		t.Fatalf("real GCP shape props = %#v, want empty matched_origin_uid and %s/%s", props, BypassStateUnknown, ReasonNoMatchingOrigin)
	}
}

type phasePublisherStub struct {
	mu sync.Mutex
	fn func()
}

func (p *phasePublisherStub) PublishGraphProjectionPhases(_ context.Context, rows []readiness.PhaseState) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(rows) > 0 && p.fn != nil {
		p.fn()
	}
	return nil
}

func hasMetricName(rm metricdata.ResourceMetrics, want string) bool {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == want {
				return true
			}
		}
	}
	return false
}

func cfEnv(factID, scopeID, genID, factKind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		ScopeID:          scopeID,
		GenerationID:     genID,
		FactKind:         factKind,
		SchemaVersion:    "1.0.0",
		CollectorKind:    "cloudflare",
		StableFactKey:    factKind + ":" + factID,
		SourceConfidence: facts.SourceConfidenceObserved,
		SourceRef:        facts.Ref{SourceSystem: "cloudflare", SourceRecordID: factID},
		ObservedAt:       time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
		Payload:          payload,
	}
}

func awsResourceFact(scopeID, accountID, region, resourceType, resourceID, arn string, attrs map[string]any) cloudflare.OriginCandidateFact {
	raw, _ := json.Marshal(map[string]any{
		"account_id":    accountID,
		"region":        region,
		"resource_type": resourceType,
		"resource_id":   resourceID,
		"arn":           arn,
		"attributes":    attrs,
	})
	return cloudflare.OriginCandidateFact{
		FactID:   "aws-" + resourceType + "-" + resourceID,
		ScopeID:  scopeID,
		FactKind: cloud.AWSResourceFactKind,
		Payload:  string(raw),
	}
}

func awsSGRuleFact(groupID, direction, sourceKind, sourceValue string, isInternet bool) cloudflare.OriginCandidateFact {
	raw, _ := json.Marshal(map[string]any{
		"account_id":   "123456789012",
		"region":       "us-east-1",
		"group_id":     groupID,
		"direction":    direction,
		"ip_protocol":  "tcp",
		"source_kind":  sourceKind,
		"source_value": sourceValue,
		"is_internet":  isInternet,
	})
	return cloudflare.OriginCandidateFact{
		FactID:   "sgr-" + groupID + "-" + sourceValue,
		ScopeID:  "aws:123456789012:us-east-1:ec2",
		FactKind: cloud.AWSSecurityGroupRuleFactKind,
		Payload:  string(raw),
	}
}

func awsListenerFact(albARN, listenerARN string, port int, defaultActions []map[string]any) cloudflare.OriginCandidateFact {
	return awsResourceFact("aws:123456789012:us-east-1:elbv2", "123456789012", "us-east-1", "aws_elbv2_listener", listenerARN, listenerARN, map[string]any{
		"load_balancer_arn": albARN,
		"port":              port,
		"default_actions":   defaultActions,
	})
}

func awsListenerRuleFact(listenerARN, priority string, isDefault bool, actions, conditions []map[string]any) cloudflare.OriginCandidateFact {
	ruleARN := listenerARN + "/rule/" + priority
	return awsResourceFact("aws:123456789012:us-east-1:elbv2", "123456789012", "us-east-1", "aws_elbv2_rule", ruleARN, ruleARN, map[string]any{
		"listener_arn": listenerARN,
		"priority":     priority,
		"is_default":   isDefault,
		"actions":      actions,
		"conditions":   conditions,
	})
}

func gcpResourceFact(scopeID, projectID, location, assetType, fullName string, attrs map[string]any, anchors []string) cloudflare.OriginCandidateFact {
	raw, _ := json.Marshal(map[string]any{
		"full_resource_name":  fullName,
		"asset_type":          assetType,
		"project_id":          projectID,
		"location":            location,
		"correlation_anchors": anchors,
		"attributes":          attrs,
	})
	return cloudflare.OriginCandidateFact{
		FactID:   "gcp-" + fullName,
		ScopeID:  scopeID,
		FactKind: cloud.GCPCloudResourceFactKind,
		Payload:  string(raw),
	}
}

func buildTestOriginIndex(t *testing.T, facts []cloudflare.OriginCandidateFact) *originIndex {
	t.Helper()
	idx, err := buildOriginIndex(cloudflare.NewOriginCandidateFacts(facts...))
	if err != nil {
		t.Fatalf("buildOriginIndex: %v", err)
	}
	return idx
}
