// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	secretsiamv1 "github.com/eshu-hq/eshu/sdk/go/factschema/secretsiam/v1"
)

func plainPtr[T any](value T) *T { return &value }

// fixturePayloadEnvelope loads a fixturepack payload file as a schema 1.0.0
// envelope. The existing valid fixtures predate eshu-hq/eshu-sdk#111, so they
// are the old-producer bytes the additive fields must keep decoding.
func fixturePayloadEnvelope(t *testing.T, name string) Envelope {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("fixturepack", "payloads", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return Envelope{SchemaVersion: "1.0.0", Payload: payload}
}

func TestVaultPlaintextFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	role := secretsiamv1.VaultAuthRole{
		RoleJoinKey:                 "vault-role:abc",
		MountJoinKey:                plainPtr("vault-mount:k8s"),
		BoundServiceAccountJoinKeys: []string{"k8s-sa:payments/api"},
		TokenPolicyJoinKeys:         []string{"vault-policy:payments-read"},
		MountPath:                   plainPtr("auth/kubernetes/"),
		RoleName:                    plainPtr("payments-api"),
		AuthMethod:                  plainPtr("kubernetes"),
		Namespace:                   plainPtr("platform/"),
		VaultClusterID:              plainPtr("vault-prod"),
		PolicyNames:                 []string{"payments-read"},
		BoundServiceAccounts:        []string{"payments-api"},
		BoundNamespaces:             []string{"payments"},
		BoundAWSARNs:                []string{"arn:aws:iam::123456789012:role/payments"},
		BoundGCPServiceAccounts:     []string{"payments@demo-proj.iam.gserviceaccount.com"},
		BoundAudiences:              []string{"vault"},
		BoundClaimsKeys:             []string{"project_path"},
		AliasNameSource:             plainPtr("serviceaccount_uid"),
	}
	assertVaultRoundTrip(t, role, EncodeVaultAuthRole, DecodeVaultAuthRole)

	policy := secretsiamv1.VaultACLPolicy{
		PolicyJoinKey:  "vault-policy:payments-read",
		PolicyName:     plainPtr("payments-read"),
		Namespace:      plainPtr("platform/"),
		VaultClusterID: plainPtr("vault-prod"),
		RuleCount:      plainPtr(1),
		Rules: []secretsiamv1.VaultACLPolicyRule{{
			PathFingerprint:         plainPtr("fp:path:1"),
			PathDepth:               plainPtr(4),
			Capabilities:            []string{"read", "list"},
			Path:                    plainPtr("secret/data/payments/*"),
			DeniedParametersPresent: plainPtr(true),
			AllowedParametersKeys:   []string{"ttl"},
		}},
	}
	assertVaultRoundTrip(t, policy, EncodeVaultACLPolicy, DecodeVaultACLPolicy)

	kv := secretsiamv1.VaultKVMetadata{
		MountJoinKey:       "vault-mount:secret",
		KVPathFingerprint:  "fp:kv:1",
		PathDepth:          plainPtr(2),
		MountPath:          plainPtr("secret/"),
		KVPath:             plainPtr("payments/api"),
		Namespace:          plainPtr("platform/"),
		VaultClusterID:     plainPtr("vault-prod"),
		CurrentVersion:     plainPtr(int64(7)),
		MaxVersions:        plainPtr(int64(10)),
		CASRequired:        plainPtr(true),
		CustomMetadataKeys: []string{"owner", "rotation"},
	}
	assertVaultRoundTrip(t, kv, EncodeVaultKVMetadata, DecodeVaultKVMetadata)

	authMount := secretsiamv1.VaultAuthMount{
		VaultClusterID: "vault-prod", Provider: "vault", CollectorInstanceID: "vault-live",
		RedactionPolicyVersion: "v1", AuthMethod: "kubernetes", MountJoinKey: "vault-mount:k8s",
		MountPath:   plainPtr("auth/kubernetes/"),
		Namespace:   plainPtr("platform/"),
		Accessor:    plainPtr("auth_kubernetes_1a2b3c4d"),
		Description: plainPtr("payments cluster login"),
		Local:       plainPtr(false),
	}
	assertVaultRoundTrip(t, authMount, EncodeVaultAuthMount, DecodeVaultAuthMount)

	engine := secretsiamv1.VaultSecretEngineMount{
		VaultClusterID: "vault-prod", Provider: "vault", CollectorInstanceID: "vault-live",
		RedactionPolicyVersion: "v1", MountJoinKey: "vault-mount:pki", MountType: "pki",
		MountPath:       plainPtr("pki/"),
		EngineType:      plainPtr("pki"),
		EngineVersion:   plainPtr("v1.15.0+builtin.vault"),
		Namespace:       plainPtr("platform/"),
		Accessor:        plainPtr("pki_9f8e7d6c"),
		Description:     plainPtr("internal issuing CA"),
		ConfiguredRoles: []string{"internal-services"},
	}
	assertVaultRoundTrip(t, engine, EncodeVaultSecretEngineMount, DecodeVaultSecretEngineMount)

	entity := secretsiamv1.VaultIdentityEntity{
		VaultClusterID: "vault-prod", Provider: "vault", CollectorInstanceID: "vault-live",
		RedactionPolicyVersion: "v1", EntityJoinKey: "vault-entity:1",
		EntityID:    plainPtr("7d2e3f4a-0000-4000-8000-000000000001"),
		EntityName:  plainPtr("payments-api"),
		Namespace:   plainPtr("platform/"),
		PolicyNames: []string{"payments-read"},
		GroupIDs:    []string{"5c6d7e8f-0000-4000-8000-000000000002"},
	}
	assertVaultRoundTrip(t, entity, EncodeVaultIdentityEntity, DecodeVaultIdentityEntity)

	alias := secretsiamv1.VaultIdentityAlias{
		VaultClusterID: "vault-prod", Provider: "vault", CollectorInstanceID: "vault-live",
		RedactionPolicyVersion: "v1", AliasIDFingerprint: "fp:alias:1",
		EntityJoinKey: "vault-entity:1", MountJoinKey: "vault-mount:k8s",
		AliasName:     plainPtr("payments-api"),
		MountAccessor: plainPtr("auth_kubernetes_1a2b3c4d"),
		MountPath:     plainPtr("auth/kubernetes/"),
		Namespace:     plainPtr("platform/"),
	}
	assertVaultRoundTrip(t, alias, EncodeVaultIdentityAlias, DecodeVaultIdentityAlias)

	group := secretsiamv1.VaultIdentityGroup{
		GroupJoinKey:           "vault-group:1",
		GroupID:                plainPtr("5c6d7e8f-0000-4000-8000-000000000002"),
		GroupName:              plainPtr("payments-operators"),
		GroupType:              plainPtr("internal"),
		Namespace:              plainPtr("platform/"),
		VaultClusterID:         plainPtr("vault-prod"),
		PolicyNames:            []string{"payments-read"},
		PolicyJoinKeys:         []string{"vault-policy:payments-read"},
		MemberEntityIDs:        []string{"7d2e3f4a-0000-4000-8000-000000000001"},
		MemberGroupIDs:         []string{"6e7f8091-0000-4000-8000-000000000003"},
		AliasName:              plainPtr("payments-operators"),
		AliasMountAccessor:     plainPtr("auth_oidc_0a1b2c3d"),
		Provider:               plainPtr("vault"),
		CollectorInstanceID:    plainPtr("vault-live"),
		RedactionPolicyVersion: plainPtr("v1"),
	}
	assertVaultRoundTrip(t, group, EncodeVaultIdentityGroup, DecodeVaultIdentityGroup)
}

func assertVaultRoundTrip[T any](
	t *testing.T,
	want T,
	encode func(T) (map[string]any, error),
	decode func(Envelope) (T, error),
) {
	t.Helper()
	payload, err := encode(want)
	if err != nil {
		t.Fatalf("encode %T: %v", want, err)
	}
	// Round-trip through JSON bytes so the decode sees what storage returns.
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %T payload: %v", want, err)
	}
	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("unmarshal %T payload: %v", want, err)
	}
	got, err := decode(Envelope{SchemaVersion: "1.0.0", Payload: stored})
	if err != nil {
		t.Fatalf("decode %T: %v", want, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%T round trip mismatch\n got: %#v\nwant: %#v", want, got, want)
	}
}

// TestVaultPreExistingPayloadsStillDecode proves every additive field is
// optional: the pre-#111 fixture bytes decode and leave the new fields nil.
func TestVaultPreExistingPayloadsStillDecode(t *testing.T) {
	t.Parallel()

	role, err := DecodeVaultAuthRole(fixturePayloadEnvelope(t, "vault_auth_role.valid.json"))
	if err != nil || role.RoleName != nil || role.PolicyNames != nil {
		t.Fatalf("old vault_auth_role: err=%v role_name=%v policy_names=%v", err, role.RoleName, role.PolicyNames)
	}
	policy, err := DecodeVaultACLPolicy(fixturePayloadEnvelope(t, "vault_acl_policy.valid.json"))
	if err != nil || policy.PolicyName != nil || policy.RuleCount != nil {
		t.Fatalf("old vault_acl_policy: err=%v policy_name=%v", err, policy.PolicyName)
	}
	for _, rule := range policy.Rules {
		if rule.Path != nil || rule.AllowedParametersKeys != nil {
			t.Fatalf("old vault_acl_policy rule carries new fields: %#v", rule)
		}
	}
	kv, err := DecodeVaultKVMetadata(fixturePayloadEnvelope(t, "vault_kv_metadata.valid.json"))
	if err != nil || kv.KVPath != nil || kv.CustomMetadataKeys != nil {
		t.Fatalf("old vault_kv_metadata: err=%v kv_path=%v", err, kv.KVPath)
	}
	mount, err := DecodeVaultAuthMount(fixturePayloadEnvelope(t, "vault_auth_mount.valid.json"))
	if err != nil || mount.MountPath != nil || mount.Accessor != nil {
		t.Fatalf("old vault_auth_mount: err=%v mount_path=%v", err, mount.MountPath)
	}
	engine, err := DecodeVaultSecretEngineMount(fixturePayloadEnvelope(t, "vault_secret_engine_mount.valid.json"))
	if err != nil || engine.EngineType != nil || engine.ConfiguredRoles != nil {
		t.Fatalf("old vault_secret_engine_mount: err=%v engine_type=%v", err, engine.EngineType)
	}
	entity, err := DecodeVaultIdentityEntity(fixturePayloadEnvelope(t, "vault_identity_entity.valid.json"))
	if err != nil || entity.EntityName != nil || entity.GroupIDs != nil {
		t.Fatalf("old vault_identity_entity: err=%v entity_name=%v", err, entity.EntityName)
	}
	alias, err := DecodeVaultIdentityAlias(fixturePayloadEnvelope(t, "vault_identity_alias.valid.json"))
	if err != nil || alias.AliasName != nil || alias.MountPath != nil {
		t.Fatalf("old vault_identity_alias: err=%v alias_name=%v", err, alias.AliasName)
	}
}

func TestVaultIdentityGroupRejectsMissingOrMalformedJoinKey(t *testing.T) {
	t.Parallel()

	cases := map[string]map[string]any{
		"missing group_join_key": {"group_name": "payments-operators"},
		"null group_join_key":    {"group_join_key": nil},
		"numeric group_join_key": {"group_join_key": 42},
		"numeric group_name":     {"group_join_key": "vault-group:1", "group_name": 7},
		"object member_ids":      {"group_join_key": "vault-group:1", "member_entity_ids": map[string]any{"a": "b"}},
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeVaultIdentityGroup(Envelope{SchemaVersion: "1.0.0", Payload: payload})
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) || decodeErr.Classification != ClassificationInputInvalid {
				t.Fatalf("DecodeVaultIdentityGroup(%v) error = %v, want input_invalid", payload, err)
			}
		})
	}

	got, err := DecodeVaultIdentityGroup(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{"group_join_key": ""}})
	if err != nil || got.GroupJoinKey != "" {
		t.Fatalf("present-but-empty group_join_key: got %#v, err %v; want decode success", got, err)
	}
	if FactKindVaultIdentityGroup != "vault_identity_group" {
		t.Fatalf("FactKindVaultIdentityGroup = %q", FactKindVaultIdentityGroup)
	}
}

// vaultForbiddenFieldFragments are payload key fragments that would carry a
// secret value, lease, or credential. No Vault struct may declare a key that
// contains one. token_policy_join_keys predates this rule and carries policy
// join keys, not tokens; it is the only exemption.
var vaultForbiddenFieldFragments = []string{
	"secret_id", "secret_value", "lease_id", "token", "password", "credential",
	"private_key", "client_secret", "hmac_key", "wrapping", "data_value", "role_id",
}

func TestVaultStructsDeclareNoSecretValueFields(t *testing.T) {
	t.Parallel()

	types := []reflect.Type{
		reflect.TypeOf(secretsiamv1.VaultAuthRole{}),
		reflect.TypeOf(secretsiamv1.VaultACLPolicy{}),
		reflect.TypeOf(secretsiamv1.VaultACLPolicyRule{}),
		reflect.TypeOf(secretsiamv1.VaultKVMetadata{}),
		reflect.TypeOf(secretsiamv1.VaultAuthMount{}),
		reflect.TypeOf(secretsiamv1.VaultSecretEngineMount{}),
		reflect.TypeOf(secretsiamv1.VaultIdentityEntity{}),
		reflect.TypeOf(secretsiamv1.VaultIdentityAlias{}),
		reflect.TypeOf(secretsiamv1.VaultIdentityGroup{}),
	}
	for _, typ := range types {
		for _, key := range jsonKeysOf(typ) {
			if key == "token_policy_join_keys" {
				continue
			}
			for _, fragment := range vaultForbiddenFieldFragments {
				if strings.Contains(key, fragment) {
					t.Fatalf("%s declares %q, which contains forbidden fragment %q", typ.Name(), key, fragment)
				}
			}
		}
	}
}

// jsonKeysOf lists the json key names a struct declares, recursing into
// nested struct and []struct fields.
func jsonKeysOf(typ reflect.Type) []string {
	var keys []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name, _, skip := parseJSONTag(field.Tag.Get("json"), field.Name)
		if skip || field.PkgPath != "" {
			continue
		}
		keys = append(keys, name)
		inner := field.Type
		for inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Slice {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Struct {
			keys = append(keys, jsonKeysOf(inner)...)
		}
	}
	return keys
}
