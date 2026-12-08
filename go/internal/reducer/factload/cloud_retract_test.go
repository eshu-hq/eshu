// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

type stubFactLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (s stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return s.envelopes, s.err
}

type recordingCloudRetracter struct {
	calls     [][]string
	sources   []string
	retracted int
	err       error
}

func (r *recordingCloudRetracter) RetractDeadCloudResourceNodes(_ context.Context, uids []string, evidenceSource string) (int, error) {
	r.calls = append(r.calls, append([]string(nil), uids...))
	r.sources = append(r.sources, evidenceSource)
	return r.retracted, r.err
}

func TestCloudResourceRowUIDSetFiltersBlankUIDs(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{"uid": "cloud_resource:a"},
		{"uid": ""},
		{"other": "ignored"},
		{"uid": "cloud_resource:b"},
	}
	got := CloudResourceRowUIDSet(rows)
	want := map[string]struct{}{
		"cloud_resource:a": {},
		"cloud_resource:b": {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CloudResourceRowUIDSet() = %v, want %v", got, want)
	}
}

func TestRetractDeadCloudResourceNodesDiffsAndSortsPredecessorUIDs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	loader := stubFactLoader{envelopes: []facts.Envelope{{FactKind: "cloudflare_zone"}}}
	priorGen := func(_ context.Context, _, _ string) (string, bool, error) {
		return "gen-1", true, nil
	}
	extract := func(_ []facts.Envelope) (map[string]struct{}, error) {
		return map[string]struct{}{
			"cloud_resource:keep": {},
			"cloud_resource:z":    {},
			"cloud_resource:a":    {},
		}, nil
	}
	current := map[string]struct{}{"cloud_resource:keep": {}}

	retracter := &recordingCloudRetracter{retracted: 2}
	n, err := RetractDeadCloudResourceNodes(
		ctx, loader, priorGen, retracter,
		"cloudflare:acc:global", "gen-2",
		[]string{"cloudflare_zone"}, extract, current, "reducer/cloudflare",
	)
	if err != nil {
		t.Fatalf("RetractDeadCloudResourceNodes() error = %v", err)
	}
	if n != 2 {
		t.Fatalf("retracted = %d, want 2", n)
	}
	wantUIDs := [][]string{{"cloud_resource:a", "cloud_resource:z"}}
	if !reflect.DeepEqual(retracter.calls, wantUIDs) {
		t.Fatalf("retracter calls = %v, want %v", retracter.calls, wantUIDs)
	}
	if !reflect.DeepEqual(retracter.sources, []string{"reducer/cloudflare"}) {
		t.Fatalf("retracter sources = %v, want [reducer/cloudflare]", retracter.sources)
	}
}

func TestRetractDeadCloudResourceNodesSkipsWhenNoPriorOrNoDeadUIDs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	retracter := &recordingCloudRetracter{retracted: 1}

	n, err := RetractDeadCloudResourceNodes(
		ctx, stubFactLoader{}, nil, retracter,
		"cloudflare:acc:global", "gen-1",
		[]string{"cloudflare_zone"}, nil, nil, "reducer/cloudflare",
	)
	if err != nil || n != 0 || len(retracter.calls) != 0 {
		t.Fatalf("nil priorGeneration: n=%d err=%v calls=%v", n, err, retracter.calls)
	}

	noPrior := func(_ context.Context, _, _ string) (string, bool, error) { return "", false, nil }
	n, err = RetractDeadCloudResourceNodes(
		ctx, stubFactLoader{}, noPrior, retracter,
		"cloudflare:acc:global", "gen-1",
		[]string{"cloudflare_zone"}, nil, nil, "reducer/cloudflare",
	)
	if err != nil || n != 0 || len(retracter.calls) != 0 {
		t.Fatalf("missing prior generation: n=%d err=%v calls=%v", n, err, retracter.calls)
	}

	hasPrior := func(_ context.Context, _, _ string) (string, bool, error) { return "gen-1", true, nil }
	sameUIDs := func(_ []facts.Envelope) (map[string]struct{}, error) {
		return map[string]struct{}{"cloud_resource:keep": {}}, nil
	}
	n, err = RetractDeadCloudResourceNodes(
		ctx, stubFactLoader{}, hasPrior, retracter,
		"cloudflare:acc:global", "gen-2",
		[]string{"cloudflare_zone"}, sameUIDs, map[string]struct{}{"cloud_resource:keep": {}}, "reducer/cloudflare",
	)
	if err != nil || n != 0 || len(retracter.calls) != 0 {
		t.Fatalf("empty diff: n=%d err=%v calls=%v", n, err, retracter.calls)
	}

	failRetracter := &recordingCloudRetracter{err: errors.New("boom")}
	_, err = RetractDeadCloudResourceNodes(
		ctx, stubFactLoader{}, hasPrior, failRetracter,
		"cloudflare:acc:global", "gen-2",
		[]string{"cloudflare_zone"}, sameUIDs, map[string]struct{}{}, "reducer/cloudflare",
	)
	if err == nil {
		t.Fatal("expected error from failing retracter, got nil")
	}
}
