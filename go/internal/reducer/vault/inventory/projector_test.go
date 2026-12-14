// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

var observed = time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)

type stubLoader struct{ envelopes []facts.Envelope }

func (s stubLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return s.envelopes, nil
}

type recordingWriter struct {
	writes []pgvault.Write
	err    error
}

func (r *recordingWriter) Replace(_ context.Context, w pgvault.Write) (pgvault.Result, error) {
	r.writes = append(r.writes, w)
	return pgvault.Result{Upserted: int64(len(w.Entries))}, r.err
}

func env(kind, gen string, token int64, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: kind + "-" + gen, ScopeID: "vault:a", GenerationID: gen, FactKind: kind, SchemaVersion: "1.0.0",
		FencingToken: token, ObservedAt: observed, Payload: payload,
	}
}

func base() map[string]any {
	return map[string]any{"vault_cluster_id": "cluster-a", "provider": "vault", "collector_instance_id": "c1", "redaction_policy_version": "v1"}
}

func with(m map[string]any, kv ...any) map[string]any {
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func fullSnapshot() []facts.Envelope {
	return []facts.Envelope{
		env(factsidentity.VaultAuthMountFactKind, "g2", 3, with(base(), "auth_method", "kubernetes", "mount_join_key", "mnt-k8s",
			"mount_path", "kubernetes/", "default_lease_ttl_seconds", 3600, "description", "prod cluster auth")),
		env(factsidentity.VaultAuthRoleFactKind, "g2", 3, map[string]any{
			"role_join_key": "role-1", "role_name": "app",
			"policy_names": []any{"b", "a"}, "token_policy_join_keys": []any{"pol-1"}, "bound_service_accounts": []any{"app-sa"},
		}),
		env(factsidentity.VaultACLPolicyFactKind, "g2", 5, map[string]any{
			"policy_join_key": "pol-1", "policy_name": "app-read",
			"rules": []any{
				map[string]any{"path": "secret/data/app/*", "capabilities": []any{"read", "list"}},
				map[string]any{"path": "auth/token/create", "capabilities": []any{"update"}, "denied_parameters_present": true},
			},
		}),
		env(factsidentity.VaultSecretEngineMountFactKind, "g2", 3, with(base(), "mount_join_key", "mnt-kv", "mount_type", "kv", "kv_version", "2")),
		env(factsidentity.VaultKVMetadataFactKind, "g2", 3, map[string]any{"mount_join_key": "mnt-kv", "kv_path_fingerprint": "fp1", "kv_path": "app/config"}),
		env(factsidentity.VaultIdentityEntityFactKind, "g2", 3, with(base(), "entity_join_key", "ent-1", "entity_name", "svc", "alias_count", 1)),
		env(factsidentity.VaultIdentityAliasFactKind, "g2", 3, with(base(), "alias_id_fingerprint", "al-1", "entity_join_key", "ent-1", "mount_join_key", "mnt-k8s")),
		env(factsidentity.VaultIdentityGroupFactKind, "g2", 3, map[string]any{"group_join_key": "grp-1", "group_name": "admins", "member_entity_ids": []any{"e2", "e1"}}),
	}
}

func TestProjectCompleteSnapshotWritesEveryKindAndPrunes(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	p := NewProjector(stubLoader{envelopes: fullSnapshot()}, writer, nil)
	if _, err := p.ProjectVaultInventory(context.Background(), "vault:a", "g2"); err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	w := writer.writes[0]
	if len(w.Entries) != 8 {
		t.Fatalf("entries = %d, want one per Vault kind", len(w.Entries))
	}
	kinds := map[pgvault.EntityKind]pgvault.Entry{}
	for _, e := range w.Entries {
		kinds[e.EntityKind] = e
		if e.GenerationID != "g2" || e.FactID == "" {
			t.Fatalf("entry %s fence=%+v fact=%q", e.EntityKind, e.Fence, e.FactID)
		}
	}
	if kv := kinds[pgvault.KindKVMetadata]; kv.EntityKey != "mnt-kv|fp1" || kv.KVPath != "app/config" {
		t.Fatalf("kv entry = %+v", kv)
	}
	policy := kinds[pgvault.KindACLPolicy]
	if len(policy.Rules) != 2 || policy.RuleCount != 2 || len(policy.Capabilities) != 3 || policy.Capabilities[0] != "list" {
		t.Fatalf("policy = %+v", policy)
	}
	if role := kinds[pgvault.KindAuthRole]; role.PolicyNames[0] != "a" || role.Metadata.PolicyJoinKeys[0] != "pol-1" {
		t.Fatalf("role = %+v", role)
	}
	if w.Snapshot == nil || w.Snapshot.Token != 5 || w.Snapshot.GenerationID != "g2" || !w.Snapshot.ObservedAt.Equal(observed) {
		t.Fatalf("snapshot = %+v, want the generation's max fence", w.Snapshot)
	}
}

func TestProjectCoverageWarningMakesSnapshotPartial(t *testing.T) {
	t.Parallel()
	envelopes := append(fullSnapshot(), env(factsidentity.SecretsIAMCoverageWarningFactKind, "g2", 3,
		with(base(), "warning_kind", "permission_denied", "source_state", "partial")))
	writer := &recordingWriter{}
	if _, err := NewProjector(stubLoader{envelopes: envelopes}, writer, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2"); err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	if writer.writes[0].Snapshot != nil {
		t.Fatal("a generation with a coverage warning must not prune")
	}
	if len(writer.writes[0].Entries) != 8 {
		t.Fatalf("entries = %d", len(writer.writes[0].Entries))
	}
}

func TestProjectQuarantinedFactMakesSnapshotPartial(t *testing.T) {
	t.Parallel()
	envelopes := append(fullSnapshot(), env(factsidentity.VaultAuthRoleFactKind, "g2", 3, map[string]any{"role_name": "no-key"}))
	writer := &recordingWriter{}
	count, err := NewProjector(stubLoader{envelopes: envelopes}, writer, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2")
	if err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	if len(count) != 1 || writer.writes[0].Snapshot != nil {
		t.Fatalf("quarantined=%d snapshot=%v, want 1 and no prune", len(count), writer.writes[0].Snapshot)
	}
}

func TestProjectTombstoneAndOtherGenerations(t *testing.T) {
	t.Parallel()
	tomb := env(factsidentity.VaultACLPolicyFactKind, "g2", 6, map[string]any{"policy_join_key": "pol-gone"})
	tomb.IsTombstone = true
	old := env(factsidentity.VaultACLPolicyFactKind, "g1", 9, map[string]any{"policy_join_key": "pol-old"})
	other := env(factsidentity.VaultACLPolicyFactKind, "g2", 1, map[string]any{"policy_join_key": "pol-x"})
	other.ScopeID = "vault:b"
	writer := &recordingWriter{}
	if _, err := NewProjector(stubLoader{envelopes: []facts.Envelope{tomb, old, other}}, writer, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2"); err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	w := writer.writes[0]
	if len(w.Entries) != 0 || len(w.Deletions) != 1 || w.Deletions[0].EntityKey != "pol-gone" {
		t.Fatalf("write = %+v", w)
	}
	if w.Snapshot == nil || w.Snapshot.Token != 6 {
		t.Fatalf("snapshot = %+v", w.Snapshot)
	}
}

func TestProjectEntriesCarryNoSecretMaterial(t *testing.T) {
	t.Parallel()
	writer := &recordingWriter{}
	if _, err := NewProjector(stubLoader{envelopes: fullSnapshot()}, writer, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2"); err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	for _, e := range writer.writes[0].Entries {
		if e.EntityKind == pgvault.KindAuthMount && (e.MountPath != "kubernetes/" || e.AuthMethod != "kubernetes") {
			t.Fatalf("auth mount = %+v", e)
		}
	}
	// The mount's description and lease TTL have no destination field; the
	// pgvault security test proves no field could carry them.
}

func TestProjectFailsOnWriterErrorAndMissingDependencies(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	if _, err := NewProjector(stubLoader{envelopes: fullSnapshot()}, &recordingWriter{err: boom}, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2"); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := (&Projector{Writer: &recordingWriter{}}).ProjectVaultInventory(context.Background(), "s", "g"); !errors.Is(err, errFactLoaderRequired) {
		t.Fatalf("err = %v", err)
	}
	if _, err := (&Projector{FactLoader: stubLoader{}}).ProjectVaultInventory(context.Background(), "s", "g"); !errors.Is(err, errWriterRequired) {
		t.Fatalf("err = %v", err)
	}
}
