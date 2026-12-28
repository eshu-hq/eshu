// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	directAWSSA      = "sha256:sa-direct-aws"
	directAWSSubject = "sha256:direct-web-identity-subject"
	directAWSRoleARN = "arn:aws:iam::123456789012:role/direct-aws"
	// vaultPinnedChainID and vaultPinnedRoleUID are the pre-change outputs
	// for the Vault-present fixture in
	// TestBuildSecretsIAMVaultPresentChainUnchanged, captured from the
	// build before the direct AWS path existed.
	vaultPinnedChainID = "identity_trust_chain:6648c2c7370d81c9bd5bb005d93162caaf42476252c6a2cc4ddd6b15d50035f6"
	vaultPinnedRoleUID = "fd08b35e555ec776edf40354b9363872ef75d975518f1aa240e03ecd09382170"
)

func directAWSSAWorkload(sa string) []facts.Envelope {
	return []facts.Envelope{
		secretsIAMReducerFact("sa-"+sa, factsidentity.KubernetesServiceAccountFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider": "kubernetes", "service_account_join_key": sa,
		}),
		secretsIAMReducerFact("workload-"+sa, factsidentity.KubernetesWorkloadIdentityUseFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider": "kubernetes", "service_account_join_key": sa,
			"workload_object_id": "workload-" + sa, "workload_kind": "deployments",
		}),
	}
}

func directAWSIRSA(id, sa, arn, subject string) facts.Envelope {
	return secretsIAMReducerFact(id, factsidentity.EKSIRSAAnnotationFactKind, "k8s-scope", "k8s-gen", map[string]any{
		"provider": "kubernetes", "service_account_join_key": sa, "role_arn": arn,
		"web_identity_subject_fingerprint": subject,
	})
}

func directAWSPodIdentity(id, sa, arn string) facts.Envelope {
	return secretsIAMReducerFact(id, factsidentity.EKSPodIdentityAssociationFactKind, "k8s-scope", "k8s-gen", map[string]any{
		"provider": "kubernetes", "service_account_join_key": sa, "role_arn": arn,
	})
}

func directAWSPrincipal(id, arn string) facts.Envelope {
	return secretsIAMReducerFact(id, factsidentity.AWSIAMPrincipalFactKind, "aws-scope", "aws-gen", map[string]any{
		"provider": "aws_iam", "principal_arn": arn, "principal_type": "aws_iam_role",
		"account_id": "123456789012", "region": "us-east-1",
	})
}

func directAWSTrust(id, arn string, payload map[string]any) facts.Envelope {
	payload["provider"] = "aws_iam"
	payload["role_arn"] = arn
	return secretsIAMReducerFact(id, factsidentity.AWSIAMTrustPolicyFactKind, "aws-scope", "aws-gen", payload)
}

func directAWSExactTrust(id, arn, subject string) facts.Envelope {
	return directAWSTrust(id, arn, map[string]any{
		"effect": "Allow", "actions": []string{"sts:assumerolewithwebidentity"},
		"web_identity_subject_fingerprints": []string{subject},
		"web_identity_subject_wildcard":     false,
	})
}

func directAWSExactEnvelopes() []facts.Envelope {
	envs := directAWSSAWorkload(directAWSSA)
	envs = append(envs,
		directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
		directAWSPrincipal("principal", directAWSRoleARN),
		directAWSExactTrust("trust", directAWSRoleARN, directAWSSubject),
	)
	return envs
}

func buildDirectAWS(t *testing.T, envs []facts.Envelope) SecretsIAMTrustChainReadModels {
	t.Helper()
	models, _, err := BuildSecretsIAMTrustChainReadModels(envs)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels() error = %v, want nil", err)
	}
	return models
}

// IRSA + principal + exact trust with NO Vault emits an exact direct chain,
// and the graph projection writes only the service-account and IAM-role
// edges (no Vault nodes or edges).
func TestBuildSecretsIAMDirectAWSIRSAExactChainAndGraphRows(t *testing.T) {
	t.Parallel()

	envs := directAWSExactEnvelopes()
	models := buildDirectAWS(t, envs)
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v (gaps %#v)", got, want, models.IdentityTrustChains, models.PostureGaps)
	}
	chain := models.IdentityTrustChains[0]
	if chain.State != SecretsIAMTrustChainStateExact || chain.Confidence != "exact" {
		t.Fatalf("chain state/confidence = %q/%q, want exact/exact", chain.State, chain.Confidence)
	}
	if chain.VaultRoleJoinKey != "" || chain.VaultMountJoinKey != "" || chain.VaultPolicyJoinKeys != nil {
		t.Fatalf("direct chain carries Vault fields: %#v", chain)
	}
	if chain.IAMRoleFingerprint == "" || chain.IAMRoleFingerprint == directAWSRoleARN {
		t.Fatalf("IAMRoleFingerprint = %q, want redacted fingerprint", chain.IAMRoleFingerprint)
	}
	if chain.IAMRoleCloudResourceUID == "" {
		t.Fatal("IAMRoleCloudResourceUID is blank, want resolvable CloudResource uid")
	}
	if chain.IAMRoleAssumeMode != secretsIAMAssumeModeWebIdentity {
		t.Fatalf("IAMRoleAssumeMode = %q, want %q", chain.IAMRoleAssumeMode, secretsIAMAssumeModeWebIdentity)
	}
	if len(models.SecretAccessPaths) != 0 {
		t.Fatalf("SecretAccessPaths = %#v, want none without Vault", models.SecretAccessPaths)
	}
	for _, gap := range models.PostureGaps {
		if gap.GapType == "missing_identity_provider_hop" {
			t.Fatalf("unexpected missing_identity_provider_hop for direct AWS chain: %#v", models.PostureGaps)
		}
	}

	rows, quarantined, err := ProjectSecretsIAMGraphRows(envs, "k8s-scope", "k8s-gen")
	if err != nil || len(quarantined) != 0 {
		t.Fatalf("ProjectSecretsIAMGraphRows() = quarantined %v, err %v", quarantined, err)
	}
	if got := len(rows.UsesServiceAccountEdges); got != 1 {
		t.Fatalf("UsesServiceAccountEdges = %d, want 1: %#v", got, rows)
	}
	if got := len(rows.AssumesIAMRoleEdges); got != 1 {
		t.Fatalf("AssumesIAMRoleEdges = %d, want 1: %#v", got, rows)
	}
	edge := rows.AssumesIAMRoleEdges[0]
	if got := edge["cloud_resource_uid"]; got != chain.IAMRoleCloudResourceUID {
		t.Fatalf("assumes edge cloud_resource_uid = %v, want %q", got, chain.IAMRoleCloudResourceUID)
	}
	if got := edge["assume_mode"]; got != secretsIAMAssumeModeWebIdentity {
		t.Fatalf("assumes edge assume_mode = %v, want %q", got, secretsIAMAssumeModeWebIdentity)
	}
	if len(rows.VaultAuthRoleNodes) != 0 || len(rows.VaultPolicyNodes) != 0 ||
		len(rows.AuthenticatesVaultRoleEdges) != 0 || len(rows.UsesVaultPolicyEdges) != 0 ||
		len(rows.GrantsSecretReadEdges) != 0 || len(rows.CloudAuthenticatesVaultRoleEdges) != 0 {
		t.Fatalf("direct chain projected Vault graph rows: %#v", rows)
	}
	if got := len(rows.ServiceAccountNodes); got != 1 {
		t.Fatalf("ServiceAccountNodes = %d, want 1", got)
	}
}

// EKS Pod Identity takes the same direct path when the trust names the
// pods.eks.amazonaws.com service principal exactly.
func TestBuildSecretsIAMDirectAWSPodIdentityExactChain(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:iam::123456789012:role/direct-pod-identity"
	envs := directAWSSAWorkload(directAWSSA)
	envs = append(envs,
		directAWSPodIdentity("pod-identity", directAWSSA, arn),
		directAWSPrincipal("principal", arn),
		directAWSTrust("trust", arn, map[string]any{
			"effect": "Allow", "actions": []string{"sts:AssumeRole"},
			"assume_principals": []string{"pods.eks.amazonaws.com"},
		}),
	)
	models := buildDirectAWS(t, envs)
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v (gaps %#v)", got, want, models.IdentityTrustChains, models.PostureGaps)
	}
	chain := models.IdentityTrustChains[0]
	if chain.State != SecretsIAMTrustChainStateExact {
		t.Fatalf("chain.State = %q, want exact", chain.State)
	}
	if chain.IAMRoleAssumeMode != secretsIAMAssumeModePodIdentity {
		t.Fatalf("IAMRoleAssumeMode = %q, want %q", chain.IAMRoleAssumeMode, secretsIAMAssumeModePodIdentity)
	}
	if chain.VaultRoleJoinKey != "" || chain.VaultPolicyJoinKeys != nil {
		t.Fatalf("direct Pod Identity chain carries Vault fields: %#v", chain)
	}
}

// An annotation with no aws_iam_principal (and no Vault) is a
// missing_iam_principal gap in the unresolved state, never a chain.
func TestBuildSecretsIAMDirectAWSMissingPrincipalGap(t *testing.T) {
	t.Parallel()

	envs := directAWSSAWorkload(directAWSSA)
	envs = append(envs,
		directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
		directAWSExactTrust("trust", directAWSRoleARN, directAWSSubject),
	)
	models := buildDirectAWS(t, envs)
	if got := len(models.IdentityTrustChains); got != 0 {
		t.Fatalf("IdentityTrustChains len = %d, want 0: %#v", got, models.IdentityTrustChains)
	}
	gap := secretsIAMPostureGapByType(t, models, "missing_iam_principal")
	if gap.State != SecretsIAMTrustChainStateUnresolved {
		t.Fatalf("gap.State = %q, want %q", gap.State, SecretsIAMTrustChainStateUnresolved)
	}
}

// A trust that is not an exact match (wildcard, Deny, wrong subject,
// missing web-identity action, or a Pod Identity trust without the EKS
// service principal) is a partial missing_exact_iam_trust gap, no chain.
func TestBuildSecretsIAMDirectAWSMissingExactTrustGap(t *testing.T) {
	t.Parallel()

	cases := map[string]func() []facts.Envelope{
		"wildcard subject": func() []facts.Envelope {
			envs := directAWSSAWorkload(directAWSSA)
			return append(envs,
				directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
				directAWSPrincipal("principal", directAWSRoleARN),
				directAWSTrust("trust", directAWSRoleARN, map[string]any{
					"effect": "Allow", "actions": []string{"sts:assumerolewithwebidentity"},
					"web_identity_subject_fingerprints": []string{directAWSSubject},
					"web_identity_subject_wildcard":     true,
				}),
			)
		},
		"deny effect": func() []facts.Envelope {
			envs := directAWSSAWorkload(directAWSSA)
			return append(envs,
				directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
				directAWSPrincipal("principal", directAWSRoleARN),
				directAWSTrust("trust", directAWSRoleARN, map[string]any{
					"effect": "Deny", "actions": []string{"sts:assumerolewithwebidentity"},
					"web_identity_subject_fingerprints": []string{directAWSSubject},
				}),
			)
		},
		"wrong subject": func() []facts.Envelope {
			envs := directAWSSAWorkload(directAWSSA)
			return append(envs,
				directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
				directAWSPrincipal("principal", directAWSRoleARN),
				directAWSExactTrust("trust", directAWSRoleARN, "sha256:someone-else"),
			)
		},
		"missing web identity action": func() []facts.Envelope {
			envs := directAWSSAWorkload(directAWSSA)
			return append(envs,
				directAWSIRSA("irsa", directAWSSA, directAWSRoleARN, directAWSSubject),
				directAWSPrincipal("principal", directAWSRoleARN),
				directAWSTrust("trust", directAWSRoleARN, map[string]any{
					"effect": "Allow", "actions": []string{"sts:assumerole"},
					"web_identity_subject_fingerprints": []string{directAWSSubject},
				}),
			)
		},
		"pod identity without eks principal": func() []facts.Envelope {
			envs := directAWSSAWorkload(directAWSSA)
			return append(envs,
				directAWSPodIdentity("pod-identity", directAWSSA, directAWSRoleARN),
				directAWSPrincipal("principal", directAWSRoleARN),
				directAWSTrust("trust", directAWSRoleARN, map[string]any{
					"effect": "Allow", "actions": []string{"sts:AssumeRole"},
					"assume_principals": []string{"ec2.amazonaws.com"},
				}),
			)
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			models := buildDirectAWS(t, build())
			if got := len(models.IdentityTrustChains); got != 0 {
				t.Fatalf("IdentityTrustChains len = %d, want 0: %#v", got, models.IdentityTrustChains)
			}
			gap := secretsIAMPostureGapByType(t, models, "missing_exact_iam_trust")
			if gap.State != SecretsIAMTrustChainStatePartial {
				t.Fatalf("gap.State = %q, want %q", gap.State, SecretsIAMTrustChainStatePartial)
			}
		})
	}
}

// Two IAM roles on one service account (no Vault) emit two distinct chains
// with deterministic IDs across rebuilds.
func TestBuildSecretsIAMDirectAWSTwoRolesDistinctDeterministicChains(t *testing.T) {
	t.Parallel()

	arnB := "arn:aws:iam::123456789012:role/direct-aws-b"
	subjectB := "sha256:direct-web-identity-subject-b"
	envs := directAWSSAWorkload(directAWSSA)
	envs = append(envs,
		directAWSIRSA("irsa-a", directAWSSA, directAWSRoleARN, directAWSSubject),
		directAWSPrincipal("principal-a", directAWSRoleARN),
		directAWSExactTrust("trust-a", directAWSRoleARN, directAWSSubject),
		directAWSIRSA("irsa-b", directAWSSA, arnB, subjectB),
		directAWSPrincipal("principal-b", arnB),
		directAWSExactTrust("trust-b", arnB, subjectB),
	)
	first := buildDirectAWS(t, envs)
	if got, want := len(first.IdentityTrustChains), 2; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d: %#v", got, want, first.IdentityTrustChains)
	}
	ids := map[string]bool{}
	for _, chain := range first.IdentityTrustChains {
		if chain.State != SecretsIAMTrustChainStateExact || chain.VaultRoleJoinKey != "" {
			t.Fatalf("unexpected chain: %#v", chain)
		}
		ids[chain.ChainID] = true
	}
	if len(ids) != 2 {
		t.Fatalf("chain IDs are not distinct: %v", ids)
	}
	second := buildDirectAWS(t, envs)
	if len(second.IdentityTrustChains) != 2 {
		t.Fatalf("rebuild chains = %#v", second.IdentityTrustChains)
	}
	for _, chain := range second.IdentityTrustChains {
		if !ids[chain.ChainID] {
			t.Fatalf("rebuild chain ID %q not in first build %v (non-deterministic)", chain.ChainID, ids)
		}
	}
}

// A Vault-present service account keeps exactly the chain it had before the
// direct path existed — same ChainID (pinned from the pre-change build),
// no duplicate direct chain.
func TestBuildSecretsIAMVaultPresentChainUnchanged(t *testing.T) {
	t.Parallel()

	sa := "sha256:sa-checkout-payments"
	subject := "sha256:web-identity-subject"
	arn := "arn:aws:iam::123456789012:role/payments-api"
	envs := []facts.Envelope{
		secretsIAMReducerFact("sa", factsidentity.KubernetesServiceAccountFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider": "kubernetes", "service_account_join_key": sa,
		}),
		secretsIAMReducerFact("workload", factsidentity.KubernetesWorkloadIdentityUseFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider": "kubernetes", "service_account_join_key": sa,
			"workload_object_id": "workload-stable-id", "workload_kind": "deployments",
		}),
		directAWSIRSA("irsa", sa, arn, subject),
		directAWSPrincipal("principal", arn),
		directAWSExactTrust("trust", arn, subject),
		secretsIAMReducerFact("vault-role", factsidentity.VaultAuthRoleFactKind, "vault-scope", "vault-gen", map[string]any{
			"provider": "vault", "auth_method": "kubernetes",
			"role_join_key": "sha256:vault-role", "mount_join_key": "sha256:vault-mount",
			"bound_service_account_join_keys": []string{sa},
			"token_policy_join_keys":          []string{"sha256:vault-policy"},
		}),
	}
	models := buildDirectAWS(t, envs)
	if got, want := len(models.IdentityTrustChains), 1; got != want {
		t.Fatalf("IdentityTrustChains len = %d, want %d (no direct duplicate): %#v", got, want, models.IdentityTrustChains)
	}
	chain := models.IdentityTrustChains[0]
	if chain.ChainID != vaultPinnedChainID {
		t.Fatalf("Vault chain ChainID = %q, want pinned pre-change %q", chain.ChainID, vaultPinnedChainID)
	}
	if chain.IAMRoleCloudResourceUID != vaultPinnedRoleUID {
		t.Fatalf("Vault chain IAMRoleCloudResourceUID = %q, want pinned %q", chain.IAMRoleCloudResourceUID, vaultPinnedRoleUID)
	}
	if chain.VaultRoleJoinKey != "sha256:vault-role" || chain.VaultMountJoinKey != "sha256:vault-mount" {
		t.Fatalf("Vault chain lost its Vault hop: %#v", chain)
	}
}

// A service account with no IAM role, no Vault role, and no GCP binding
// keeps the pre-existing missing_identity_provider_hop gap verbatim.
func TestBuildSecretsIAMMissingIdentityProviderHopUnchanged(t *testing.T) {
	t.Parallel()

	models := buildDirectAWS(t, directAWSSAWorkload(directAWSSA))
	gap := secretsIAMPostureGapByType(t, models, "missing_identity_provider_hop")
	if gap.State != SecretsIAMTrustChainStateUnresolved {
		t.Fatalf("gap.State = %q, want %q", gap.State, SecretsIAMTrustChainStateUnresolved)
	}
	if want := "service account is missing IAM role or Vault Kubernetes auth-role evidence"; gap.Reason != want {
		t.Fatalf("gap.Reason = %q, want %q", gap.Reason, want)
	}
	if got := len(models.IdentityTrustChains); got != 0 {
		t.Fatalf("IdentityTrustChains len = %d, want 0", got)
	}
}

// The handler counts direct (no-Vault) AWS outcomes on the dedicated
// counter and stamps the same counts on its span, so an operator can see
// direct IRSA volume and missing-principal gaps without reading facts.
func TestSecretsIAMTrustChainHandlerDirectAWSTelemetry(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(meterProvider.Meter("secretsiam-direct-aws"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tracerProvider.Shutdown(context.Background()) })

	orphanSA := "sha256:sa-direct-orphan"
	envs := directAWSExactEnvelopes()
	envs = append(envs, directAWSSAWorkload(orphanSA)...)
	envs = append(envs,
		directAWSIRSA("irsa-orphan", orphanSA, "arn:aws:iam::123456789012:role/orphan", directAWSSubject),
		directAWSExactTrust("trust-orphan", "arn:aws:iam::123456789012:role/orphan", directAWSSubject),
	)
	handler := SecretsIAMTrustChainHandler{
		EvidenceLoader: &recordingSecretsIAMTrustChainEvidenceLoader{
			envelopes: envs,
			stats:     SecretsIAMTrustChainLoadStats{SeedFactCount: len(envs), LoadedFactCount: len(envs)},
		},
		Writer:      &recordingSecretsIAMTrustChainWriter{},
		Tracer:      tracerProvider.Tracer("secretsiam-direct-aws"),
		Instruments: inst,
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-direct", ScopeID: "k8s-scope", GenerationID: "k8s-gen",
		Domain: reducercontract.DomainSecretsIAMTrustChain, SourceSystem: "secrets_iam_posture",
		Cause: "secrets/IAM source facts observed",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_secrets_iam_aws_identity_outcomes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range sum.DataPoints {
				for _, kv := range point.Attributes.ToSlice() {
					if string(kv.Key) != telemetry.MetricDimensionOutcome {
						t.Fatalf("unexpected label %q on direct AWS counter", kv.Key)
					}
					got[kv.Value.AsString()] += point.Value
				}
			}
		}
	}
	want := map[string]int64{secretsIAMDirectOutcomeExact: 1, secretsIAMDirectOutcomeMissingPrincipal: 1}
	if len(got) != len(want) {
		t.Fatalf("direct AWS outcomes = %v, want %v", got, want)
	}
	for outcome, wantValue := range want {
		if got[outcome] != wantValue {
			t.Fatalf("outcome %q = %d, want %d (all %v)", outcome, got[outcome], wantValue, got)
		}
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	attrs := map[string]int64{}
	for _, kv := range spans[0].Attributes() {
		attrs[string(kv.Key)] = kv.Value.AsInt64()
	}
	if got := attrs["secrets_iam_trust_chain.direct_aws_chains"]; got != 1 {
		t.Fatalf("span direct_aws_chains = %d, want 1 (attrs %v)", got, attrs)
	}
	if got := attrs["secrets_iam_trust_chain.missing_iam_principal_gaps"]; got != 1 {
		t.Fatalf("span missing_iam_principal_gaps = %d, want 1 (attrs %v)", got, attrs)
	}
}

func TestCountSecretsIAMDirectAWSMutationGuards(t *testing.T) {
	t.Parallel()

	models := SecretsIAMTrustChainReadModels{
		IdentityTrustChains: []SecretsIAMIdentityTrustChain{
			{
				State:                        SecretsIAMTrustChainStatePartial,
				ServiceAccountJoinKey:        "sa-partial",
				IAMRoleFingerprint:           "sha256:role-partial",
				VaultRoleJoinKey:             "",
				GCPServiceAccountFingerprint: "",
			},
			{
				State:                        SecretsIAMTrustChainStateExact,
				ServiceAccountJoinKey:        "sa-no-iam",
				IAMRoleFingerprint:           "",
				VaultRoleJoinKey:             "",
				GCPServiceAccountFingerprint: "",
			},
			{
				State:                        SecretsIAMTrustChainStateExact,
				ServiceAccountJoinKey:        "sa-vault",
				IAMRoleFingerprint:           "sha256:role-vault",
				VaultRoleJoinKey:             "sha256:vault-role",
				GCPServiceAccountFingerprint: "",
			},
			{
				State:                        SecretsIAMTrustChainStateExact,
				ServiceAccountJoinKey:        "sa-gcp",
				IAMRoleFingerprint:           "sha256:role-gcp",
				VaultRoleJoinKey:             "",
				GCPServiceAccountFingerprint: "sha256:gcp-sa",
			},
			{
				State:                        SecretsIAMTrustChainStateExact,
				ServiceAccountJoinKey:        "sa-direct",
				IAMRoleFingerprint:           "sha256:role-direct",
				VaultRoleJoinKey:             "",
				GCPServiceAccountFingerprint: "",
			},
		},
		PostureGaps: []SecretsIAMPostureGap{
			{GapType: secretsIAMDirectOutcomeMissingPrincipal, ServiceAccountJoinKey: "sa-vault"},
			{GapType: secretsIAMDirectOutcomeMissingExactTrust, ServiceAccountJoinKey: "sa-vault"},
			{GapType: secretsIAMDirectOutcomeMissingPrincipal, ServiceAccountJoinKey: "sa-direct-gap"},
			{GapType: secretsIAMDirectOutcomeMissingExactTrust, ServiceAccountJoinKey: "sa-direct-trust-gap"},
		},
	}

	got := countSecretsIAMDirectAWS(models)
	want := secretsIAMDirectAWSCounts{exact: 1, missingPrincipal: 1, missingExactTrust: 1}
	if got != want {
		t.Fatalf("countSecretsIAMDirectAWS() = %+v, want %+v", got, want)
	}
}

func TestBuildSecretsIAMGCPBindingWithIRSAAndNoVaultDoesNotEmitDirectAWSChain(t *testing.T) {
	t.Parallel()

	const (
		saKey   = "sha256:sa-gcp-plus-irsa"
		roleARN = "arn:aws:iam::123456789012:role/irsa-alongside-gcp"
		subject = "sha256:sub-gcp-plus-irsa"
	)
	envelopes := directAWSSAWorkload(saKey)
	envelopes = append(envelopes,
		secretsIAMReducerFact("gcp-bind-1", factsidentity.KubernetesGCPWorkloadIdentityBindingFactKind, "k8s-scope", "k8s-gen", map[string]any{
			"provider":                                  "kubernetes",
			"service_account_join_key":                  saKey,
			"gcp_service_account_email_digest":          "sha256:gcp-email",
			"gcp_workload_identity_subject_fingerprint": "sha256:gcp-sub",
		}),
		directAWSIRSA("irsa-1", saKey, roleARN, subject),
		directAWSPrincipal("principal-1", roleARN),
		directAWSExactTrust("trust-1", roleARN, subject),
	)

	models := buildDirectAWS(t, envelopes)
	for _, chain := range models.IdentityTrustChains {
		if isSecretsIAMDirectAWSChain(chain) {
			t.Fatalf("unexpected direct AWS chain when GCP binding is present: %+v", chain)
		}
	}
	for _, gap := range models.PostureGaps {
		if gap.GapType == "missing_identity_provider_hop" {
			t.Fatalf("unexpected missing_identity_provider_hop gap when GCP binding is present: %+v", gap)
		}
	}
}
