// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	projAccount = "111111111111"
	projRegion  = "us-east-1"
)

// fakeExposureGraph answers the resource_id and arn lookups from fixed nodes,
// honoring the account filter the real Cypher applies.
type fakeExposureGraph struct {
	nodes []map[string]any
	err   error
	calls []map[string]any
}

func (g *fakeExposureGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls = append(g.calls, params)
	if g.err != nil {
		return nil, g.err
	}
	var field, param string
	switch {
	case strings.Contains(cypher, "resource_id: target_rid"):
		field, param = "resource_id", "resource_ids"
	case strings.Contains(cypher, "arn: target_arn"):
		field, param = "arn", "arns"
	default:
		return nil, errors.New("unexpected cypher: " + cypher)
	}
	if params["account_id"] != projAccount {
		return nil, nil
	}
	wanted, _ := params[param].([]string)
	var out []map[string]any
	for _, n := range g.nodes {
		if slices.Contains(wanted, n[field].(string)) {
			out = append(out, n)
		}
	}
	return out, nil
}

func exposureNode(uid, resourceID, arn, region, tier string, ports []any) map[string]any {
	return map[string]any{
		"uid": uid, "resource_id": resourceID, "arn": arn, "region": region,
		"exposure_tier": tier, "open_internet_ports": ports,
	}
}

// capturingPostureExposureStore runs the resolver over fixed keys the way
// PostureStore.ReconcileExposure does and records what it resolved.
type capturingPostureExposureStore struct {
	keys     []cloudposture.ExposureResourceKey
	resolved map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure
	account  string
	region   string
	err      error
}

func (s *capturingPostureExposureStore) ReconcileExposure(ctx context.Context, accountID, region string, resolve cloudposture.ExposureResolver) (cloudposture.ExposureReconcileResult, error) {
	s.account, s.region = accountID, region
	if s.err != nil {
		return cloudposture.ExposureReconcileResult{}, s.err
	}
	resolved, err := resolve(ctx, accountID, s.keys)
	if err != nil {
		return cloudposture.ExposureReconcileResult{}, err
	}
	s.resolved = resolved
	return cloudposture.ExposureReconcileResult{Candidates: len(s.keys), Classified: len(resolved)}, nil
}

func ec2Key(id string) cloudposture.ExposureResourceKey {
	return cloudposture.ExposureResourceKey{ResourceType: "aws_ec2_instance", ResourceID: id}
}

func TestGraphPostureExposureProjectorResolvesCanonicalGraphExposure(t *testing.T) {
	t.Parallel()

	arnOnly := cloudposture.ExposureResourceKey{
		ResourceType: "aws_lambda_function",
		ResourceID:   "arn:aws:lambda:us-east-1:111111111111:function:checkout",
		ResourceARN:  "arn:aws:lambda:us-east-1:111111111111:function:checkout",
	}
	graph := &fakeExposureGraph{nodes: []map[string]any{
		// positive: direct public, ports unsorted with duplicates and an invalid 0.
		exposureNode("uid-pub", "i-0123456789abcdef0", "", projRegion, string(ExposureTierPublicDirectReachable), []any{int64(443), int64(22), int64(22), int64(0)}),
		// negative: verified private.
		exposureNode("uid-priv", "i-0123456789abcdef1", "", projRegion, string(ExposureTierPrivate), []any{}),
		// unknown: node exists, no exposure derived.
		exposureNode("uid-unk", "i-0123456789abcdef2", "", projRegion, "", nil),
		// same resource_id in another region must not leak into us-east-1.
		exposureNode("uid-west", "i-0123456789abcdef3", "", "us-west-2", string(ExposureTierPublicDirectReachable), []any{int64(22)}),
		// ambiguous: two distinct nodes share one resource_id in-region.
		exposureNode("uid-amb-a", "i-0123456789abcdef4", "", projRegion, string(ExposureTierPublicViaLB), []any{}),
		exposureNode("uid-amb-b", "i-0123456789abcdef4", "", projRegion, string(ExposureTierPrivate), []any{}),
		// out-of-enum tier fails closed.
		exposureNode("uid-bad", "i-0123456789abcdef5", "", projRegion, "internet_exposed", []any{int64(80)}),
		// ARN-only match through the arn lookup, ports as float64 (JSON decode shape).
		exposureNode("uid-lambda", "checkout", arnOnly.ResourceARN, projRegion, string(ExposureTierPublicViaLBReachable), []any{float64(443)}),
	}}
	store := &capturingPostureExposureStore{keys: []cloudposture.ExposureResourceKey{
		ec2Key("i-0123456789abcdef0"), ec2Key("i-0123456789abcdef1"), ec2Key("i-0123456789abcdef2"),
		ec2Key("i-0123456789abcdef3"), ec2Key("i-0123456789abcdef4"), ec2Key("i-0123456789abcdef5"),
		ec2Key("i-missing"), arnOnly,
	}}
	projector := GraphPostureExposureProjector{Graph: graph, Store: store}

	if _, err := projector.ProjectPostureExposure(context.Background(), projAccount, projRegion); err != nil {
		t.Fatalf("ProjectPostureExposure() error = %v", err)
	}
	if store.account != projAccount || store.region != projRegion {
		t.Fatalf("store called with (%q, %q)", store.account, store.region)
	}
	want := map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure{
		ec2Key("i-0123456789abcdef0"): {ExposureTier: string(ExposureTierPublicDirectReachable), OpenInternetPorts: []int32{22, 443}},
		ec2Key("i-0123456789abcdef1"): {ExposureTier: string(ExposureTierPrivate), OpenInternetPorts: []int32{}},
		arnOnly:                       {ExposureTier: string(ExposureTierPublicViaLBReachable), OpenInternetPorts: []int32{443}},
	}
	if len(store.resolved) != len(want) {
		t.Fatalf("resolved = %+v, want exactly %+v (unknown, cross-region, ambiguous, invalid, missing stay unresolved)", store.resolved, want)
	}
	for k, w := range want {
		got, ok := store.resolved[k]
		if !ok || got.ExposureTier != w.ExposureTier || !slices.Equal(got.OpenInternetPorts, w.OpenInternetPorts) {
			t.Fatalf("resolved[%+v] = %+v (ok=%v), want %+v", k, got, ok, w)
		}
	}
}

func TestGraphPostureExposureProjectorBatchesGraphLookups(t *testing.T) {
	t.Parallel()

	keys := make([]cloudposture.ExposureResourceKey, 0, 5)
	for _, id := range []string{"i-a", "i-b", "i-c", "i-d", "i-e"} {
		keys = append(keys, ec2Key(id))
	}
	graph := &fakeExposureGraph{}
	projector := GraphPostureExposureProjector{Graph: graph, Store: &capturingPostureExposureStore{keys: keys}, BatchSize: 2}
	if _, err := projector.ProjectPostureExposure(context.Background(), projAccount, projRegion); err != nil {
		t.Fatalf("ProjectPostureExposure() error = %v", err)
	}
	// 5 resource ids in batches of 2 -> 3 lookups; no ARNs -> no arn lookups.
	if len(graph.calls) != 3 {
		t.Fatalf("graph calls = %d, want 3 bounded batches", len(graph.calls))
	}
}

func TestGraphPostureExposureProjectorPropagatesFailures(t *testing.T) {
	t.Parallel()

	boom := errors.New("neo4j unavailable")
	projector := GraphPostureExposureProjector{
		Graph: &fakeExposureGraph{err: boom},
		Store: &capturingPostureExposureStore{keys: []cloudposture.ExposureResourceKey{ec2Key("i-a")}},
	}
	if _, err := projector.ProjectPostureExposure(context.Background(), projAccount, projRegion); !errors.Is(err, boom) {
		t.Fatalf("graph failure err = %v, want wrapped %v", err, boom)
	}
	storeErr := errors.New("postgres unavailable")
	projector = GraphPostureExposureProjector{Graph: &fakeExposureGraph{}, Store: &capturingPostureExposureStore{err: storeErr}}
	if _, err := projector.ProjectPostureExposure(context.Background(), projAccount, projRegion); !errors.Is(err, storeErr) {
		t.Fatalf("store failure err = %v, want wrapped %v", err, storeErr)
	}
	if _, err := (GraphPostureExposureProjector{}).ProjectPostureExposure(context.Background(), projAccount, projRegion); err == nil {
		t.Fatal("unwired projector must fail loudly, got nil error")
	}
}

type recordingPostureExposureProjector struct {
	calls [][2]string
	err   error
}

func (p *recordingPostureExposureProjector) ProjectPostureExposure(_ context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error) {
	p.calls = append(p.calls, [2]string{accountID, region})
	return cloudposture.ExposureReconcileResult{}, p.err
}

func TestProjectPostureExposureForScope(t *testing.T) {
	t.Parallel()

	p := &recordingPostureExposureProjector{}
	if err := projectPostureExposureForScope(context.Background(), p, "ec2_direct", "aws:111111111111:us-east-1:ec2"); err != nil {
		t.Fatalf("project error = %v", err)
	}
	if err := projectPostureExposureForScope(context.Background(), p, "ec2_direct", "aws:111111111111:us-west-2"); err != nil {
		t.Fatalf("project error = %v", err)
	}
	// Non-AWS scopes and a nil projector are no-ops, not errors.
	if err := projectPostureExposureForScope(context.Background(), p, "ec2_direct", "scope-1"); err != nil {
		t.Fatalf("non-aws scope error = %v", err)
	}
	if err := projectPostureExposureForScope(context.Background(), nil, "ec2_direct", "aws:111111111111:us-east-1"); err != nil {
		t.Fatalf("nil projector error = %v", err)
	}
	want := [][2]string{{projAccount, "us-east-1"}, {projAccount, "us-west-2"}}
	if !slices.Equal(p.calls, want) {
		t.Fatalf("projector calls = %v, want %v", p.calls, want)
	}
	boom := errors.New("reconcile failed")
	if err := projectPostureExposureForScope(context.Background(), &recordingPostureExposureProjector{err: boom}, "ec2_direct", "aws:111111111111:us-east-1"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped %v", err, boom)
	}
}

func TestEC2InternetExposureMaterializationProjectsPostureExposureAfterGraphWrite(t *testing.T) {
	t.Parallel()

	intent := ec2InternetExposureIntent()
	intent.ScopeID = "aws:111111111111:us-east-1:ec2"
	projector := &recordingPostureExposureProjector{}
	writer := &recordingEC2InternetExposureNodeWriter{}
	handler := EC2InternetExposureMaterializationHandler{
		FactLoader:               &stubFactLoader{envelopes: ec2InternetExposureFixture()},
		NodeWriter:               writer,
		PostureExposureProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if writer.writeCalls != 1 || len(projector.calls) != 1 || projector.calls[0] != [2]string{projAccount, projRegion} {
		t.Fatalf("writeCalls=%d projector calls=%v, want one write then one (%s, %s) projection", writer.writeCalls, projector.calls, projAccount, projRegion)
	}

	failing := handler
	failing.PostureExposureProjector = &recordingPostureExposureProjector{err: errors.New("reconcile failed")}
	if _, err := failing.Handle(context.Background(), intent); err == nil {
		t.Fatal("projection failure must fail the intent so the queue retries it")
	}

	// No-op generation (no rows written and retract skipped) skips posture exposure projection.
	noopProjector := &recordingPostureExposureProjector{}
	noopHandler := EC2InternetExposureMaterializationHandler{
		FactLoader:               &stubFactLoader{},
		NodeWriter:               &recordingEC2InternetExposureNodeWriter{},
		PriorGenerationCheck:     func(context.Context, string, string) (bool, error) { return false, nil },
		PostureExposureProjector: noopProjector,
	}
	if _, err := noopHandler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("noop Handle() error = %v", err)
	}
	if len(noopProjector.calls) != 0 {
		t.Fatalf("noop generation projector calls = %v, want 0 when len(rows)==0 && skipRetract", noopProjector.calls)
	}
}

func TestCommitIndirectExposureProjectsPostureExposureWhenWired(t *testing.T) {
	t.Parallel()

	res := IndirectExposureResult{NodeRows: []map[string]any{{"uid": "b1"}}}
	projector := &recordingPostureExposureProjector{}
	inner := &recordingOrderIndirectWriter{}
	writer := WithPostureExposureProjection(inner, projector)
	if err := CommitIndirectExposure(context.Background(), writer, "aws:111111111111:us-east-1:elbv2", "gen-1", false, false, res); err != nil {
		t.Fatalf("CommitIndirectExposure() error = %v", err)
	}
	if !slices.Contains(inner.events, "write_nodes") || len(projector.calls) != 1 || projector.calls[0] != [2]string{projAccount, projRegion} {
		t.Fatalf("events=%v projector calls=%v, want graph commit then one projection", inner.events, projector.calls)
	}
	// Unwrapped writers keep the pre-#12549 behavior: no projection.
	if err := CommitIndirectExposure(context.Background(), &recordingOrderIndirectWriter{}, "aws:111111111111:us-east-1:elbv2", "gen-1", false, false, res); err != nil {
		t.Fatalf("CommitIndirectExposure(unwrapped) error = %v", err)
	}
	if WithPostureExposureProjection(inner, nil) != IndirectExposureWriter(inner) {
		t.Fatal("a nil projector must return the writer unchanged")
	}
	failing := WithPostureExposureProjection(&recordingOrderIndirectWriter{}, &recordingPostureExposureProjector{err: errors.New("reconcile failed")})
	if err := CommitIndirectExposure(context.Background(), failing, "aws:111111111111:us-east-1:elbv2", "gen-1", false, false, res); err == nil {
		t.Fatal("projection failure must fail the commit")
	}
}
