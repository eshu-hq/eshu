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

func xrdPayloadWithID(t *testing.T, entityID string, metadata map[string]any) []byte {
	t.Helper()
	payload := map[string]any{"entity_type": "CrossplaneXRD", "entity_metadata": metadata}
	if entityID != "" {
		payload["entity_id"] = entityID
	}
	raw, err := json.Marshal(payload)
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
// an XRD with neither kind or no group yields none. Composite keys for
// Composition redrive carry (group, composite_kind, xrd_uid), skip empty
// entity_id, and never include claim_kind.
func TestLoadActiveXRDJoinKeysIncludesCompositeKinds(t *testing.T) {
	t.Parallel()

	sweeper := CrossplaneSatisfiedByRedriveSweeper{DB: xrdPayloadDB{payloads: [][]byte{
		xrdPayloadWithID(t, "xrd:irsa", map[string]any{"group": "platform.example.com", "kind": "XIRSARole", "claim_kind": ""}),
		xrdPayloadWithID(t, "xrd:s3-a", map[string]any{"group": "platform.example.com", "kind": "XS3Bucket", "claim_kind": "S3Bucket"}),
		xrdPayloadWithID(t, "xrd:s3-a", map[string]any{"group": "platform.example.com", "kind": "XS3Bucket", "claim_kind": "S3Bucket"}),
		xrdPayloadWithID(t, "xrd:s3-b", map[string]any{"group": "platform.example.com", "kind": "XS3Bucket", "claim_kind": "S3Bucket"}),
		xrdPayloadWithID(t, "", map[string]any{"group": "platform.example.com", "kind": "XNoUID", "claim_kind": ""}),
		xrdPayloadWithID(t, "xrd:claim-only", map[string]any{"group": "claimonly.example.com", "kind": "", "claim_kind": "OnlyClaim"}),
		xrdPayloadWithID(t, "xrd:empty-kinds", map[string]any{"group": "queue.example.com", "kind": "", "claim_kind": ""}),
		xrdPayloadWithID(t, "xrd:no-group", map[string]any{"group": "", "kind": "XOrphan", "claim_kind": "Orphan"}),
	}}}

	keys, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "xrd-scope", "xrd-gen")
	if err != nil {
		t.Fatalf("loadActiveXRDJoinKeys(): %v", err)
	}
	got := make([]string, 0, len(keys.claimKeys))
	for _, key := range keys.claimKeys {
		got = append(got, key.group+"/"+key.kind)
	}
	slices.Sort(got)
	want := []string{
		"claimonly.example.com/OnlyClaim",
		"platform.example.com/S3Bucket",
		"platform.example.com/XIRSARole",
		"platform.example.com/XNoUID",
		"platform.example.com/XS3Bucket",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("claim join keys = %v, want %v", got, want)
	}

	gotComp := make([]string, 0, len(keys.compositeKeys))
	for _, key := range keys.compositeKeys {
		gotComp = append(gotComp, key.group+"/"+key.compositeKind+"@"+key.xrdUID)
	}
	slices.Sort(gotComp)
	wantComp := []string{
		"platform.example.com/XIRSARole@xrd:irsa",
		"platform.example.com/XS3Bucket@xrd:s3-a",
		"platform.example.com/XS3Bucket@xrd:s3-b",
	}
	if !slices.Equal(gotComp, wantComp) {
		t.Fatalf("composite keys = %v, want %v", gotComp, wantComp)
	}
}

func xrdPayloadWithPath(t *testing.T, entityID, pathKey, pathVal string, metadata map[string]any) []byte {
	t.Helper()
	payload := map[string]any{
		"entity_id":       entityID,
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
		xrdPayloadWithPath(t, "xrd:prod", "relative_path", "apis/database/xrd.yaml", map[string]any{"group": "prod.example.com", "kind": "XDB", "claim_kind": "DB"}),
		xrdPayloadWithPath(t, "xrd:test", "relative_path", "apis/testdata/xrd.yaml", map[string]any{"group": "test.example.com", "kind": "XTest", "claim_kind": "Test"}),
		xrdPayloadWithPath(t, "xrd:example", "path", "examples/xrd.yaml", map[string]any{"group": "example.example.com", "kind": "XExample", "claim_kind": "Example"}),
		xrdPayloadWithPath(t, "xrd:patch", "relative_path", "overlays/db-patch.yaml", map[string]any{"group": "patch.example.com", "kind": "XPatch", "claim_kind": "Patch"}),
	}}}

	keys, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "xrd-scope", "xrd-gen")
	if err != nil {
		t.Fatalf("loadActiveXRDJoinKeys(): %v", err)
	}
	got := make([]string, 0, len(keys.claimKeys))
	for _, key := range keys.claimKeys {
		got = append(got, key.group+"/"+key.kind)
	}
	slices.Sort(got)
	want := []string{
		"prod.example.com/DB",
		"prod.example.com/XDB",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("claim join keys = %v, want %v", got, want)
	}
	if len(keys.compositeKeys) != 1 || keys.compositeKeys[0] != (crossplaneRedriveXRDCompositeKey{group: "prod.example.com", compositeKind: "XDB", xrdUID: "xrd:prod"}) {
		t.Fatalf("composite keys = %+v, want single prod.example.com/XDB@xrd:prod", keys.compositeKeys)
	}
}

type errXRDRows struct {
	nextOnce bool
	called   bool
	scanErr  error
	iterErr  error
}

func (r *errXRDRows) Next() bool {
	if !r.nextOnce || r.called {
		return false
	}
	r.called = true
	return true
}
func (r *errXRDRows) Scan(...any) error { return r.scanErr }
func (r *errXRDRows) Err() error        { return r.iterErr }
func (r *errXRDRows) Close() error      { return nil }

type errXRDDB struct {
	queryErr error
	rows     db.Rows
}

func (d errXRDDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	return d.rows, nil
}

func TestCrossplaneRedriveXRDKeysEmptyAndErrorWrapping(t *testing.T) {
	t.Parallel()

	if !(crossplaneRedriveXRDKeys{}).empty() {
		t.Fatal("zero crossplaneRedriveXRDKeys.empty() = false, want true")
	}
	if (crossplaneRedriveXRDKeys{claimKeys: []crossplaneRedriveXRDJoinKey{{group: "g", kind: "K"}}}).empty() {
		t.Fatal("claimKeys-only crossplaneRedriveXRDKeys.empty() = true, want false")
	}
	if (crossplaneRedriveXRDKeys{compositeKeys: []crossplaneRedriveXRDCompositeKey{{group: "g", compositeKind: "XK", xrdUID: "x"}}}).empty() {
		t.Fatal("compositeKeys-only crossplaneRedriveXRDKeys.empty() = true, want false")
	}

	sentinel := errors.New("db sentinel")
	for name, database := range map[string]db.Queryer{
		"query error": errXRDDB{queryErr: sentinel},
		"scan error":  errXRDDB{rows: &errXRDRows{nextOnce: true, scanErr: sentinel}},
		"rows error":  errXRDDB{rows: &errXRDRows{nextOnce: false, iterErr: sentinel}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sweeper := CrossplaneSatisfiedByRedriveSweeper{DB: database}
			if _, err := sweeper.loadActiveXRDJoinKeys(context.Background(), "s", "g"); !errors.Is(err, sentinel) {
				t.Fatalf("loadActiveXRDJoinKeys() err = %v, want errors.Is(sentinel)", err)
			}
		})
	}
}
