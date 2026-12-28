// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// xrdPayloadRows serves raw CrossplaneXRD payload bytes to Scan.
type xrdPayloadRows struct {
	payloads [][]byte
	at       int
}

func (r *xrdPayloadRows) Next() bool   { r.at++; return r.at <= len(r.payloads) }
func (r *xrdPayloadRows) Err() error   { return nil }
func (r *xrdPayloadRows) Close() error { return nil }

func (r *xrdPayloadRows) Scan(dest ...any) error {
	target, ok := dest[0].(*[]byte)
	if !ok {
		return fmt.Errorf("unsupported scan target %T", dest[0])
	}
	*target = r.payloads[r.at-1]
	return nil
}

// xrdPayloadDB answers only the per-generation XRD read.
type xrdPayloadDB struct{ payloads [][]byte }

func (d xrdPayloadDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query != listActiveCrossplaneXRDsInGenerationQuery {
		return nil, errors.New("unexpected query")
	}
	return &xrdPayloadRows{payloads: d.payloads}, nil
}

func xrdPayload(t *testing.T, metadata map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"entity_type": "CrossplaneXRD", "entity_metadata": metadata})
	if err != nil {
		t.Fatalf("json.Marshal(): %v", err)
	}
	return raw
}

// TestLoadActiveXRDJoinKeysIncludesCompositeKinds pins issue #12641 on the
// redrive side: an XRD contributes one discovery key per non-empty kind — its
// claim kind and its composite kind — so an app repo whose direct XR
// projected before the XRD repo is re-driven once the XRD activates. A
// cluster-scoped-only XRD (no claim kind) still yields its composite key, and
// an XRD with neither kind or no group yields none.
func TestLoadActiveXRDJoinKeysIncludesCompositeKinds(t *testing.T) {
	t.Parallel()

	sweeper := CrossplaneSatisfiedByRedriveSweeper{DB: xrdPayloadDB{payloads: [][]byte{
		xrdPayload(t, map[string]any{"group": "platform.example.com", "kind": "XIRSARole", "claim_kind": ""}),
		xrdPayload(t, map[string]any{"group": "platform.example.com", "kind": "XS3Bucket", "claim_kind": "S3Bucket"}),
		xrdPayload(t, map[string]any{"group": "platform.example.com", "kind": "XS3Bucket", "claim_kind": "S3Bucket"}),
		xrdPayload(t, map[string]any{"group": "queue.example.com", "kind": "", "claim_kind": ""}),
		xrdPayload(t, map[string]any{"group": "", "kind": "XOrphan", "claim_kind": "Orphan"}),
	}}}

	keys, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "xrd-scope", "xrd-gen")
	if err != nil {
		t.Fatalf("loadActiveXRDJoinKeys(): %v", err)
	}
	got := make([]string, 0, len(keys))
	for _, key := range keys {
		got = append(got, key.group+"/"+key.kind)
	}
	slices.Sort(got)
	want := []string{
		"platform.example.com/S3Bucket",
		"platform.example.com/XIRSARole",
		"platform.example.com/XS3Bucket",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("join keys = %v, want %v", got, want)
	}
}

func xrdPayloadWithPath(t *testing.T, pathKey, pathVal string, metadata map[string]any) []byte {
	t.Helper()
	payload := map[string]any{
		"entity_type":     "CrossplaneXRD",
		"entity_metadata": metadata,
	}
	if pathKey != "" {
		payload[pathKey] = pathVal
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(): %v", err)
	}
	return raw
}

func TestLoadActiveXRDJoinKeysSkipsExcludedPaths(t *testing.T) {
	t.Parallel()

	sweeper := CrossplaneSatisfiedByRedriveSweeper{DB: xrdPayloadDB{payloads: [][]byte{
		xrdPayloadWithPath(t, "relative_path", "apis/database/xrd.yaml", map[string]any{"group": "prod.example.com", "kind": "XDB", "claim_kind": "DB"}),
		xrdPayloadWithPath(t, "relative_path", "apis/testdata/xrd.yaml", map[string]any{"group": "test.example.com", "kind": "XTest", "claim_kind": "Test"}),
		xrdPayloadWithPath(t, "path", "examples/xrd.yaml", map[string]any{"group": "example.example.com", "kind": "XExample", "claim_kind": "Example"}),
		xrdPayloadWithPath(t, "relative_path", "overlays/db-patch.yaml", map[string]any{"group": "patch.example.com", "kind": "XPatch", "claim_kind": "Patch"}),
	}}}

	keys, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "xrd-scope", "xrd-gen")
	if err != nil {
		t.Fatalf("loadActiveXRDJoinKeys(): %v", err)
	}
	got := make([]string, 0, len(keys))
	for _, key := range keys {
		got = append(got, key.group+"/"+key.kind)
	}
	slices.Sort(got)
	want := []string{
		"prod.example.com/DB",
		"prod.example.com/XDB",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("join keys = %v, want %v", got, want)
	}
}
