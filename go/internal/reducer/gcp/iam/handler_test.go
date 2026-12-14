// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	pgiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

var observed = time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

const (
	scope    = "gcp:project:demo:iam_policy"
	bucket   = "//storage.googleapis.com/projects/_/buckets/demo"
	assetBkt = "storage.googleapis.com/Bucket"
)

type stubLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (s stubLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, s.err
}

type recordingWriter struct {
	writes []pgiam.Write
	result pgiam.Result
	err    error
}

func (r *recordingWriter) Replace(_ context.Context, w pgiam.Write) (pgiam.Result, error) {
	r.writes = append(r.writes, w)
	return r.result, r.err
}

func envelope(kind, id, gen string, token int64, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, ScopeID: scope, GenerationID: gen, FactKind: kind, SchemaVersion: "1.0.0",
		FencingToken: token, ObservedAt: observed, Payload: payload,
	}
}

func observation(role, condition string, principals ...any) map[string]any {
	payload := map[string]any{
		"full_resource_name": bucket,
		"asset_type":         assetBkt,
		"role":               role,
		"project_id":         "demo",
		"members": []any{
			map[string]any{"member_class": "service_account", "member_fingerprint": "fp:sa"},
		},
	}
	if condition != "" {
		payload["condition_present"] = true
		payload["condition_fingerprint"] = condition
	}
	if len(principals) > 0 {
		payload["member_principals"] = principals
	}
	return payload
}

func intent() reducercontract.Intent {
	return reducercontract.Intent{IntentID: "i1", ScopeID: scope, GenerationID: "gen-2", Domain: reducercontract.DomainGCPIAMBindingReadModel}
}

func run(t *testing.T, envelopes ...facts.Envelope) (*recordingWriter, reducercontract.Result) {
	t.Helper()
	writer := &recordingWriter{}
	res, err := Handler{FactLoader: stubLoader{envelopes: envelopes}, Writer: writer}.Handle(context.Background(), intent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.writes))
	}
	return writer, res
}

func TestHandleProjectsOneRowPerBindingAndCompleteSnapshot(t *testing.T) {
	t.Parallel()
	writer, res := run(t,
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 3, observation("roles/viewer", "", "serviceAccount:svc@demo.iam.gserviceaccount.com", "allUsers")),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f2", "gen-2", 4, observation("roles/editor", "")),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f3", "gen-2", 4, observation("roles/editor", "fp:cond")),
		// Another generation's observation is not this write's.
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f0", "gen-1", 9, observation("roles/owner", "")),
	)
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result = %+v", res)
	}
	w := writer.writes[0]
	if w.ScopeID != scope || w.GenerationID != "gen-2" || len(w.Bindings) != 3 {
		t.Fatalf("write = %+v", w)
	}
	keys := map[string]bool{}
	for _, b := range w.Bindings {
		if b.BindingKey != pgiam.KeyFor(b.FullResourceName, b.AssetType, b.Role, b.ConditionFingerprint) {
			t.Fatalf("binding %s key %q is not KeyFor of its identity", b.FactID, b.BindingKey)
		}
		keys[b.BindingKey] = true
		if b.Role == "roles/owner" {
			t.Fatal("another generation's binding was written")
		}
	}
	if len(keys) != 3 {
		t.Fatalf("distinct keys = %d, want 3 (role and condition each split rows)", len(keys))
	}
	if w.Snapshot == nil || w.Snapshot.Token != 4 || !w.Snapshot.ObservedAt.Equal(observed) {
		t.Fatalf("snapshot = %+v, want the generation's max fence", w.Snapshot)
	}
}

func TestHandleFiltersPersonalPrincipals(t *testing.T) {
	t.Parallel()
	writer, _ := run(t, envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 1, observation("roles/viewer", "",
		"user:alice@example.com", "GROUP:ops@example.com", "deleted:user:bob@example.com?uid=1",
		"serviceAccount:svc@demo.iam.gserviceaccount.com")))
	b := writer.writes[0].Bindings[0]
	if !reflect.DeepEqual(b.MemberPrincipals, []string{"serviceAccount:svc@demo.iam.gserviceaccount.com"}) {
		t.Fatalf("member principals = %v, want personal principals filtered", b.MemberPrincipals)
	}
	if len(b.Members) != 1 || b.Members[0].MemberFingerprint != "fp:sa" {
		t.Fatalf("members = %+v", b.Members)
	}
}

func TestHandleCollectionWarningMakesSnapshotPartial(t *testing.T) {
	t.Parallel()
	writer, _ := run(t,
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 1, observation("roles/viewer", "")),
		envelope(cloud.GCPCollectionWarningFactKind, "w1", "gen-2", 1, map[string]any{"warning_kind": "permission_denied"}),
	)
	if writer.writes[0].Snapshot != nil {
		t.Fatal("a generation with a collection warning pruned as a complete snapshot")
	}
	if len(writer.writes[0].Bindings) != 1 {
		t.Fatalf("bindings = %d, want 1", len(writer.writes[0].Bindings))
	}
}

func TestHandleQuarantinesMalformedAndSkipsBlankIdentity(t *testing.T) {
	t.Parallel()
	missingRole := observation("roles/viewer", "")
	delete(missingRole, "role")
	blankRole := observation("   ", "")
	noMembers := observation("roles/editor", "")
	noMembers["members"] = []any{}
	writer, res := run(t,
		envelope(cloud.GCPIAMPolicyObservationFactKind, "bad", "gen-2", 1, missingRole),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "blank", "gen-2", 1, blankRole),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "empty", "gen-2", 1, noMembers),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "good", "gen-2", 1, observation("roles/owner", "")),
	)
	w := writer.writes[0]
	if len(w.Bindings) != 1 || w.Bindings[0].FactID != "good" {
		t.Fatalf("bindings = %+v, want only the good fact", w.Bindings)
	}
	if w.Snapshot != nil {
		t.Fatal("a generation with quarantined or skipped facts pruned as a complete snapshot")
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("input_invalid sub-signal = %v, want 1 (blank and empty facts are skipped, not dead-lettered)", got)
	}
}

func TestHandleTombstoneDeletesUnderFence(t *testing.T) {
	t.Parallel()
	gone := envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 2, observation("roles/viewer", ""))
	gone.IsTombstone = true
	writer, _ := run(t, gone)
	w := writer.writes[0]
	if len(w.Bindings) != 0 || len(w.Deletions) != 1 {
		t.Fatalf("write = %+v, want one deletion", w)
	}
	if w.Deletions[0].BindingKey != pgiam.KeyFor(bucket, assetBkt, "roles/viewer", "") || w.Deletions[0].Token != 2 {
		t.Fatalf("deletion = %+v", w.Deletions[0])
	}
}

func TestHandleRejectsWrongDomainAndMissingPorts(t *testing.T) {
	t.Parallel()
	wrong := intent()
	wrong.Domain = reducercontract.DomainGCPResourceMaterialization
	if _, err := (Handler{FactLoader: stubLoader{}, Writer: &recordingWriter{}}).Handle(context.Background(), wrong); err == nil {
		t.Fatal("Handle accepted another domain")
	}
	if _, err := (Handler{Writer: &recordingWriter{}}).Handle(context.Background(), intent()); !errors.Is(err, errFactLoaderRequired) {
		t.Fatalf("err = %v, want errFactLoaderRequired", err)
	}
	if _, err := (Handler{FactLoader: stubLoader{}}).Handle(context.Background(), intent()); !errors.Is(err, errWriterRequired) {
		t.Fatalf("err = %v, want errWriterRequired", err)
	}
}

func TestHandleFailsIntentOnLoadOrWriteError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	if _, err := (Handler{FactLoader: stubLoader{err: boom}, Writer: &recordingWriter{}}).Handle(context.Background(), intent()); !errors.Is(err, boom) {
		t.Fatalf("load err = %v, want wrapped boom", err)
	}
	loader := stubLoader{envelopes: []facts.Envelope{envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 1, observation("roles/viewer", ""))}}
	if _, err := (Handler{FactLoader: loader, Writer: &recordingWriter{err: boom}}).Handle(context.Background(), intent()); !errors.Is(err, boom) {
		t.Fatalf("write err = %v, want wrapped boom", err)
	}
}

// TestHandleReplayBuildsIdenticalWrite proves a replayed intent, with facts
// in any order, hands the store an identical write, so with the store's
// equal-fence convergence a retry leaves gcp_iam_bindings_current unchanged.
func TestHandleReplayBuildsIdenticalWrite(t *testing.T) {
	t.Parallel()
	envelopes := []facts.Envelope{
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f1", "gen-2", 3, observation("roles/viewer", "", "allUsers", "serviceAccount:b@x", "serviceAccount:a@x")),
		envelope(cloud.GCPIAMPolicyObservationFactKind, "f2", "gen-2", 3, observation("roles/editor", "fp:c")),
	}
	reversed := []facts.Envelope{envelopes[1], envelopes[0]}
	first, _ := run(t, envelopes...)
	second, _ := run(t, reversed...)
	if !reflect.DeepEqual(first.writes[0], second.writes[0]) {
		t.Fatalf("replay changed the write:\n%+v\n%+v", first.writes[0], second.writes[0])
	}
}
