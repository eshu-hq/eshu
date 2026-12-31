// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestFactStoreLoadSecretsIAMTrustChainEvidenceExpandsActiveAnchors(t *testing.T) {
	t.Parallel()

	serviceAccountKey := "sha256:service-account"
	roleARN := "arn:aws:iam::123456789012:role/payments-api"
	policyKey := "sha256:vault-policy"
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-irsa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.EKSIRSAAnnotationFactKind,
					`{"service_account_join_key":"sha256:service-account","role_arn":"arn:aws:iam::123456789012:role/payments-api"}`,
				),
				secretsIAMTrustChainFactRow(
					"vault-role",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:vault-role","bound_service_account_join_keys":["sha256:service-account"],"token_policy_join_keys":["sha256:vault-policy"]}`,
				),
			}},
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)

	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := stats.SeedFactCount, 1; got != want {
		t.Fatalf("SeedFactCount = %d, want %d", got, want)
	}
	if got, want := stats.LoadedFactCount, 3; got != want {
		t.Fatalf("LoadedFactCount = %d, want %d", got, want)
	}
	if got, want := len(envelopes), 3; got != want {
		t.Fatalf("len(envelopes) = %d, want %d", got, want)
	}
	if got, want := len(db.Queries), 3; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
	activeQuery := db.Queries[1].Query
	for _, want := range []string{
		"scope.active_generation_id = fact.generation_id",
		"generation.status = 'active'",
		"fact.payload->>'service_account_join_key' = ANY($1::text[])",
		"fact.payload->'bound_service_account_join_keys' ?| $1::text[]",
		"fact.payload->>'role_arn' = ANY($2::text[])",
		"fact.payload->'token_policy_join_keys' ?| $4::text[]",
	} {
		if !strings.Contains(activeQuery, want) {
			t.Fatalf("active query missing %q:\n%s", want, activeQuery)
		}
	}
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[0]), serviceAccountKey) {
		t.Fatalf("first active expansion missing service account anchor: %#v", db.Queries[1].Args[0])
	}
	if !slices.Contains(stringsArg(t, db.Queries[2].Args[1]), roleARN) {
		t.Fatalf("second active expansion missing role ARN anchor: %#v", db.Queries[2].Args[1])
	}
	if !slices.Contains(stringsArg(t, db.Queries[2].Args[3]), policyKey) {
		t.Fatalf("second active expansion missing policy anchor: %#v", db.Queries[2].Args[3])
	}
}

func TestFactStoreLoadSecretsIAMTrustChainEvidenceExpandsGCPWorkloadIdentityAnchors(t *testing.T) {
	t.Parallel()

	serviceAccountKey := "sha256:service-account"
	emailDigest := "sha256:gcp-service-account-email"
	subjectFingerprint := "sha256:gke-subject"
	targetPrincipalFingerprint := "sha256:gcp-service-account"
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-gcp-binding",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesGCPWorkloadIdentityBindingFactKind,
					`{"service_account_join_key":"sha256:service-account","gcp_service_account_email_digest":"sha256:gcp-service-account-email","gcp_workload_identity_subject_fingerprint":"sha256:gke-subject"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"gcp-trust",
					"gcp-scope",
					"gcp-gen",
					factsidentity.GCPIAMTrustPolicyFactKind,
					`{"provider":"gcp","collector_instance_id":"collector-redacted","redaction_policy_version":"test-v1","target_principal_fingerprint":"sha256:gcp-service-account","target_service_account_email_digest":"sha256:gcp-service-account-email","role":"roles/iam.workloadIdentityUser","impersonation_mode":"workload_identity","gcp_workload_identity_subject_fingerprint":"sha256:gke-subject"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"gcp-principal",
					"gcp-scope",
					"gcp-gen",
					factsidentity.GCPIAMPrincipalFactKind,
					`{"provider":"gcp","collector_instance_id":"collector-redacted","redaction_policy_version":"test-v1","principal_fingerprint":"sha256:gcp-service-account","principal_type":"service_account"}`,
				),
				secretsIAMTrustChainFactRow(
					"gcp-permission",
					"gcp-scope",
					"gcp-gen",
					factsidentity.GCPIAMPermissionPolicyFactKind,
					`{"provider":"gcp","collector_instance_id":"collector-redacted","redaction_policy_version":"test-v1","principal_fingerprint":"sha256:gcp-service-account","principal_type":"service_account","role":"roles/secretmanager.secretAccessor","resource_full_resource_name":"//secretmanager.googleapis.com/projects/redacted/secrets/redacted","resource_is_secret":true}`,
				),
			}},
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)

	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := stats.LoadedFactCount, 4; got != want {
		t.Fatalf("LoadedFactCount = %d, want %d; envelopes=%#v", got, want, envelopes)
	}
	activeQuery := db.Queries[1].Query
	for _, want := range []string{
		"fact.payload->>'gcp_workload_identity_subject_fingerprint' = ANY($3::text[])",
		"fact.payload->>'target_principal_fingerprint' = ANY($6::text[])",
		"fact.payload->>'gcp_service_account_email_digest' = ANY($7::text[])",
		"fact.payload->>'target_service_account_email_digest' = ANY($7::text[])",
	} {
		if !strings.Contains(activeQuery, want) {
			t.Fatalf("active query missing %q:\n%s", want, activeQuery)
		}
	}
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[0]), serviceAccountKey) {
		t.Fatalf("first active expansion missing service account anchor: %#v", db.Queries[1].Args[0])
	}
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[2]), subjectFingerprint) {
		t.Fatalf("first active expansion missing GCP subject anchor: %#v", db.Queries[1].Args[2])
	}
	if !slices.Contains(stringsArg(t, db.Queries[1].Args[6]), emailDigest) {
		t.Fatalf("first active expansion missing GCP service-account email digest: %#v", db.Queries[1].Args[6])
	}
	if !slices.Contains(stringsArg(t, db.Queries[2].Args[5]), targetPrincipalFingerprint) {
		t.Fatalf("second active expansion missing target principal fingerprint: %#v", db.Queries[2].Args[5])
	}
}

func TestFactStoreLoadSecretsIAMTrustChainEvidenceClassifiesMalformedAnchor(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"aws-trust",
					"aws-scope",
					"aws-gen",
					factsidentity.AWSIAMTrustPolicyFactKind,
					`{"region":"global","provider":"aws","collector_instance_id":"collector-redacted","redaction_policy_version":"test-v1","role_arn":"arn:aws:iam::000000000000:role/redacted","policy_source":"assume_role_policy","effect":"Allow"}`,
				),
			}},
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)

	_, _, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err == nil {
		t.Fatal("LoadSecretsIAMTrustChainEvidence() error = nil, want classified input_invalid decode error")
	}
	var decodeErr *factschema.DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %T, want *factschema.DecodeError", err)
	}
	if decodeErr.Classification != factschema.ClassificationInputInvalid {
		t.Fatalf("DecodeError.Classification = %q, want %q", decodeErr.Classification, factschema.ClassificationInputInvalid)
	}
	if decodeErr.Field != "account_id" {
		t.Fatalf("DecodeError.Field = %q, want account_id", decodeErr.Field)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %T, want FailureClass", err)
	}
	if classified.FailureClass() != factschema.ClassificationInputInvalid {
		t.Fatalf("FailureClass() = %q, want %q", classified.FailureClass(), factschema.ClassificationInputInvalid)
	}
	var retryable interface{ Retryable() bool }
	if !errors.As(err, &retryable) {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %T, want Retryable", err)
	}
	if retryable.Retryable() {
		t.Fatal("Retryable() = true, want false for malformed contract payload")
	}
}

func TestFactStoreLoadSecretsIAMTrustChainEvidenceSkipsMalformedNonAnchor(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
				secretsIAMTrustChainFactRow(
					"vault-mount",
					"k8s-scope",
					"k8s-gen",
					factsidentity.VaultAuthMountFactKind,
					`{"provider":"vault"}`,
				),
			}},
			{Data: nil},
		},
	}
	store := newTestEvidenceLoader(db)

	envelopes, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if got, want := stats.LoadedFactCount, 2; got != want {
		t.Fatalf("LoadedFactCount = %d, want %d", got, want)
	}
	if got, want := len(envelopes), 2; got != want {
		t.Fatalf("len(envelopes) = %d, want %d", got, want)
	}
	if got, want := len(db.Queries), 2; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
}

func TestFactStoreLoadSecretsIAMTrustChainEvidenceMarksTruncatedAtExpansionLimit(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-sa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.KubernetesServiceAccountFactKind,
					`{"service_account_join_key":"sha256:service-account"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"k8s-irsa",
					"k8s-scope",
					"k8s-gen",
					factsidentity.EKSIRSAAnnotationFactKind,
					`{"service_account_join_key":"sha256:service-account","role_arn":"arn:aws:iam::123456789012:role/payments-api"}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-role",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultAuthRoleFactKind,
					`{"role_join_key":"sha256:vault-role","bound_service_account_join_keys":["sha256:service-account"],"token_policy_join_keys":["sha256:vault-policy"]}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-policy",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:vault-policy","rules":[{"path_fingerprint":"sha256:kv-path"}]}`,
				),
			}},
			{Data: [][]any{
				secretsIAMTrustChainFactRow(
					"vault-policy-next",
					"vault-scope",
					"vault-gen",
					factsidentity.VaultACLPolicyFactKind,
					`{"policy_join_key":"sha256:vault-policy","rules":[{"path_fingerprint":"sha256:kv-path-next"}]}`,
				),
			}},
		},
	}
	store := newTestEvidenceLoader(db)

	_, stats, err := store.LoadSecretsIAMTrustChainEvidence(context.Background(), reducercontract.Intent{
		ScopeID:      "k8s-scope",
		GenerationID: "k8s-gen",
		Domain:       reducer.DomainSecretsIAMTrustChain,
	})
	if err != nil {
		t.Fatalf("LoadSecretsIAMTrustChainEvidence() error = %v, want nil", err)
	}
	if !stats.Truncated {
		t.Fatal("Truncated = false, want true after expansion limit adds new anchors")
	}
	if got, want := len(db.Queries), secretsIAMTrustChainMaxExpansionPasses+1; got != want {
		t.Fatalf("QueryContext calls = %d, want %d", got, want)
	}
}

func secretsIAMTrustChainFactRow(
	factID string,
	scopeID string,
	generationID string,
	factKind string,
	payload string,
) []any {
	version, _ := factsidentity.SecretsIAMSchemaVersion(factKind)
	return []any{
		factID,
		scopeID,
		generationID,
		factKind,
		factKind + ":" + factID,
		version,
		"secrets_iam_posture",
		int64(0),
		"reported",
		"secrets_iam_posture",
		factID,
		"",
		factID,
		time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC),
		false,
		[]byte(payload),
	}
}

func stringsArg(t *testing.T, arg any) []string {
	t.Helper()
	values, ok := arg.([]string)
	if !ok {
		t.Fatalf("arg type = %T, want []string", arg)
	}
	return values
}
