// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"slices"
	"testing"

	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

const (
	testAccount = "123456789012"
	testRegion  = "us-east-1"
	testECRHost = "123456789012.dkr.ecr.us-east-1.amazonaws.com"
)

func makeECRTarget(name string) TargetResource {
	key := testECRHost + "/" + name
	return TargetResource{
		UID:          "cr:ecr:" + name,
		AccountID:    testAccount,
		Region:       testRegion,
		ResourceType: ResourceTypeECRRepository,
		ARN:          "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/" + name,
		ResourceID:   "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/" + name,
		Name:         name,
		RegistryHost: testECRHost,
		ECRRepoName:  name,
		ECRRepoKey:   key,
		OCIRepoUID:   "oci-registry://" + key,
	}
}

func makeLambdaTarget(name, imageURI string) TargetResource {
	t := TargetResource{
		UID:          "cr:lambda:" + name,
		AccountID:    testAccount,
		Region:       testRegion,
		ResourceType: ResourceTypeLambdaFunction,
		ARN:          "arn:aws:lambda:" + testRegion + ":" + testAccount + ":function:" + name,
		ResourceID:   "arn:aws:lambda:" + testRegion + ":" + testAccount + ":function:" + name,
		Name:         name,
		RegistryHost: testECRHost,
		ImageURI:     imageURI,
	}
	if imageURI != "" {
		parsed, ok := IsAllowedPrivateECRImage(imageURI, testAccount, testRegion)
		if !ok {
			t.ImageRejected = true
		} else {
			t.ParsedLambdaECR = &parsed
		}
	}
	return t
}

func TestThirdPartyAndCrossAccountImageGuard(t *testing.T) {
	t.Parallel()

	rejected := []string{
		"docker.io/library/nginx:latest",
		"index.docker.io/library/alpine:3.20",
		"registry-1.docker.io/org/app:v1",
		"ghcr.io/org/service:v2",
		"gcr.io/my-project/app:v1",
		"us-central1-docker.pkg.dev/my-project/repo/app:v1",
		"quay.io/org/worker:v1",
		"mcr.microsoft.com/dotnet/runtime:8.0",
		"registry.k8s.io/pause:3.9",
		"public.ecr.aws/lambda/python:3.12",
		"nginx:latest",
		"ubuntu/postgres:16",
		// Foreign AWS account ECR URI.
		"999999999999.dkr.ecr.us-east-1.amazonaws.com/team/api:v1",
		// Different region ECR URI.
		"123456789012.dkr.ecr.eu-west-1.amazonaws.com/team/api:v1",
	}
	for _, ref := range rejected {
		if _, ok := IsAllowedPrivateECRImage(ref, testAccount, testRegion); ok {
			t.Errorf("IsAllowedPrivateECRImage(%q) = true, want false (must reject third-party/cross-account)", ref)
		}
	}

	valid := testECRHost + "/team/orders-api:v1.2.3@sha256:abcdef0123456789"
	parsed, ok := IsAllowedPrivateECRImage(valid, testAccount, testRegion)
	if !ok {
		t.Fatalf("IsAllowedPrivateECRImage(%q) = false, want true", valid)
	}
	if parsed.CanonicalRepoKey() != testECRHost+"/team/orders-api" {
		t.Fatalf("CanonicalRepoKey() = %q, want %q", parsed.CanonicalRepoKey(), testECRHost+"/team/orders-api")
	}
}

func TestCorrelateECRTiersAndOCIMirror(t *testing.T) {
	t.Parallel()

	t.Run("tier 1 workflow build push target with OCI mirror", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/orders-api")
		wf := []pgownership.WorkflowImageRecord{
			{
				FactID:        "wf-1",
				RepositoryID:  "repo:orders",
				ImageRef:      testECRHost + "/team/orders-api:sha-123",
				CommandKind:   "docker_push",
				EvidenceClass: "workflow_image_ref",
			},
		}
		ev := GraphEvidenceSnapshot{
			ExistingOCIRepoUIDs: map[string]struct{}{target.OCIRepoUID: {}},
		}
		decisions := Correlate([]TargetResource{target}, wf, ev)
		if len(decisions) != 1 {
			t.Fatalf("len(decisions) = %d, want 1", len(decisions))
		}
		d := decisions[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisWorkflowECRBuildPushTarget || d.Confidence != 0.85 {
			t.Fatalf("unexpected decision = %+v", d)
		}
		if d.RepositoryID != "repo:orders" || d.MirrorOCIUID != target.OCIRepoUID {
			t.Fatalf("repo=%q mirror=%q, want repo:orders + %q", d.RepositoryID, d.MirrorOCIUID, target.OCIRepoUID)
		}
		if rows := d.EdgeRows(); len(rows) != 2 {
			t.Fatalf("len(EdgeRows()) = %d, want 2 (CloudResource + OciRegistryRepository mirror)", len(rows))
		}
	})

	t.Run("tier 1 and tier 2 agree combines evidence kinds", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/orders-api")
		wf := []pgownership.WorkflowImageRecord{
			{RepositoryID: "repo:orders", ImageRef: testECRHost + "/team/orders-api:v1", CommandKind: "docker_buildx", EvidenceClass: "workflow_image_ref"},
		}
		ev := GraphEvidenceSnapshot{
			OCIRepoBuiltFrom: map[string][]string{target.OCIRepoUID: {"repo:orders"}},
		}
		d := Correlate([]TargetResource{target}, wf, ev)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisWorkflowECRBuildPushTarget || d.RepositoryID != "repo:orders" {
			t.Fatalf("unexpected decision = %+v", d)
		}
		if !slices.Contains(d.EvidenceKinds, string(MatchBasisWorkflowECRBuildPushTarget)) || !slices.Contains(d.EvidenceKinds, string(MatchBasisOCIRepoExactBuiltFrom)) {
			t.Fatalf("EvidenceKinds = %v, want both tier 1 and tier 2", d.EvidenceKinds)
		}
	})

	t.Run("tier 1 and tier 2 disagree fails closed as cross_tier_conflict with no fallthrough", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/conflict")
		wf := []pgownership.WorkflowImageRecord{
			{RepositoryID: "repo:alpha", ImageRef: testECRHost + "/team/conflict:v1", CommandKind: "docker_build", EvidenceClass: "workflow_image_ref"},
		}
		ev := GraphEvidenceSnapshot{
			OCIRepoBuiltFrom: map[string][]string{target.OCIRepoUID: {"repo:beta"}},
			// Even with an unambiguous Tier 3 IaC declaration, must NOT fall through!
			IaCByMatchName: map[IaCMatchKey][]IaCDeclaration{
				{ResourceType: ResourceTypeECRRepository, MatchName: target.ECRRepoName}: {
					{RepositoryID: "repo:alpha", MatchKey: "aws_ecr_repository." + target.ECRRepoName},
				},
			},
		}
		d := Correlate([]TargetResource{target}, wf, ev)[0]
		if d.Outcome != OutcomeAmbiguous || d.Reason != "cross_tier_conflict" || len(d.EdgeRows()) != 0 {
			t.Fatalf("decision = %+v, want ambiguous cross_tier_conflict with 0 edges", d)
		}
	})

	t.Run("tier 2 oci_repo_exact_built_from", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/billing")
		ev := GraphEvidenceSnapshot{
			OCIRepoBuiltFrom: map[string][]string{target.OCIRepoUID: {"repo:billing"}},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisOCIRepoExactBuiltFrom || d.Confidence != 0.85 || d.RepositoryID != "repo:billing" {
			t.Fatalf("decision = %+v, want tier 2 oci_repo_exact_built_from", d)
		}
		// No ExistingOCIRepoUIDs -> only CloudResource edge row.
		if len(d.EdgeRows()) != 1 {
			t.Fatalf("len(EdgeRows()) = %d, want 1 when OciRegistryRepository node absent", len(d.EdgeRows()))
		}
	})

	t.Run("tier 3 iac_resource_declaration_exact and ambiguity fails closed", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/iac-repo")
		key := IaCMatchKey{ResourceType: ResourceTypeECRRepository, MatchName: target.ECRRepoName}
		ev := GraphEvidenceSnapshot{
			IaCByMatchName: map[IaCMatchKey][]IaCDeclaration{
				key: {{RepositoryID: "repo:infra-app", MatchKey: "aws_ecr_repository." + target.ECRRepoName}},
			},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisIaCResourceDeclarationExact || d.Confidence != 0.75 {
			t.Fatalf("decision = %+v, want tier 3 iac_resource_declaration_exact", d)
		}

		// Two IaC repos -> ambiguous, must NOT fall through to Tier 4.
		ev.IaCByResourceUID = map[string][]IaCDeclaration{
			target.UID: {{RepositoryID: "repo:other-infra", MatchKey: target.ARN}},
		}
		ev.GitOpsECRBridges = map[string][]GitOpsImageBridge{
			target.OCIRepoUID: {{OCIRepoUID: target.OCIRepoUID, AppUID: "app-1", RepositoryID: "repo:single-gitops"}},
		}
		ev.GitOpsRepoProfiles = map[string]GitOpsRepoProfile{
			"repo:single-gitops": {RepositoryID: "repo:single-gitops"},
		}
		dAmb := Correlate([]TargetResource{target}, nil, ev)[0]
		if dAmb.Outcome != OutcomeAmbiguous || len(dAmb.EdgeRows()) != 0 {
			t.Fatalf("ambiguous tier 3 decision = %+v, want ambiguous with 0 edges", dAmb)
		}
	})

	t.Run("tier 4 gitops bridge admits dedicated repo and rejects shared control repo", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/gitops-app")
		evDedicated := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {{OCIRepoUID: target.OCIRepoUID, AppUID: "argocd-app-1", RepositoryID: "repo:dedicated-app"}},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:dedicated-app": {
					RepositoryID:   "repo:dedicated-app",
					AppUIDs:        map[string]struct{}{"argocd-app-1": {}},
					PrivateECRKeys: map[string]struct{}{target.ECRRepoKey: {}},
				},
			},
		}
		d := Correlate([]TargetResource{target}, nil, evDedicated)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisGitOpsWorkloadImageBridge || d.Confidence != 0.70 || d.RepositoryID != "repo:dedicated-app" {
			t.Fatalf("dedicated gitops decision = %+v, want admitted tier 4", d)
		}

		// Shared GitOps/ArgoCD control repo (>=2 apps deploying >=2 distinct ECR repos) -> rejected_negative!
		evShared := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {{OCIRepoUID: target.OCIRepoUID, AppUID: "argocd-app-1", RepositoryID: "repo:gitops-platform"}},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:gitops-platform": {
					RepositoryID: "repo:gitops-platform",
					AppUIDs: map[string]struct{}{
						"argocd-app-1": {},
						"argocd-app-2": {},
					},
					PrivateECRKeys: map[string]struct{}{
						target.ECRRepoKey:               {},
						testECRHost + "/team/other-app": {},
					},
				},
			},
		}
		dShared := Correlate([]TargetResource{target}, nil, evShared)[0]
		if dShared.Outcome != OutcomeRejectedNegative || dShared.Reason != string(RejectionReasonSharedGitOpsRepo) || len(dShared.EdgeRows()) != 0 {
			t.Fatalf("shared gitops decision = %+v, want rejected_negative shared_gitops_repo with 0 edges", dShared)
		}
	})
}

func TestCorrelateLambdaTiersAndGuards(t *testing.T) {
	t.Parallel()

	t.Run("tier 1 lambda_image_exact_built_from", func(t *testing.T) {
		t.Parallel()
		target := makeLambdaTarget("orders-fn", testECRHost+"/team/orders-fn:v1")
		ev := GraphEvidenceSnapshot{
			LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{
				target.UID: {{
					LambdaUID:         target.UID,
					RepositoryID:      "repo:orders-fn",
					ImageDigest:       "sha256:1111",
					ImageRepositoryID: "oci-registry://" + testECRHost + "/team/orders-fn",
				}},
			},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisLambdaImageExactBuiltFrom || d.Confidence != 0.90 || d.RepositoryID != "repo:orders-fn" {
			t.Fatalf("decision = %+v, want tier 1 lambda_image_exact_built_from", d)
		}
	})

	t.Run("third party lambda image rejected fail closed even with graph BUILT_FROM", func(t *testing.T) {
		t.Parallel()
		target := makeLambdaTarget("thirdparty-fn", "public.ecr.aws/lambda/python:3.12")
		ev := GraphEvidenceSnapshot{
			LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{
				target.UID: {{LambdaUID: target.UID, RepositoryID: "repo:should-not-admit", ImageDigest: "sha256:2222"}},
			},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeRejectedNegative || d.Reason != string(RejectionReasonThirdPartyOrCrossAccountImage) || len(d.EdgeRows()) != 0 {
			t.Fatalf("decision = %+v, want rejected_negative third_party_or_cross_account_image", d)
		}
	})

	t.Run("tier 2 lambda_ecr_image_repo_owner resolves via ECR workflow evidence", func(t *testing.T) {
		t.Parallel()
		target := makeLambdaTarget("payments-fn", testECRHost+"/team/payments-fn:v2")
		wf := []pgownership.WorkflowImageRecord{
			{RepositoryID: "repo:payments", ImageRef: testECRHost + "/team/payments-fn:v2", CommandKind: "docker_push", EvidenceClass: "workflow_image_ref"},
		}
		d := Correlate([]TargetResource{target}, wf, GraphEvidenceSnapshot{})[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisLambdaECRImageRepoOwner || d.Confidence != 0.80 || d.RepositoryID != "repo:payments" {
			t.Fatalf("decision = %+v, want tier 2 lambda_ecr_image_repo_owner", d)
		}
	})

	t.Run("tier 3 zip lambda resolves via IaC declaration without ECR cross-contamination", func(t *testing.T) {
		t.Parallel()
		lambdaTarget := makeLambdaTarget("orders", "")
		ecrTarget := makeECRTarget("orders")
		ev := GraphEvidenceSnapshot{
			IaCByMatchName: map[IaCMatchKey][]IaCDeclaration{
				{ResourceType: ResourceTypeLambdaFunction, MatchName: "orders"}: {
					{RepositoryID: "repo:serverless-app", MatchKey: "aws_lambda_function.orders"},
				},
			},
		}
		decisions := Correlate([]TargetResource{lambdaTarget, ecrTarget}, nil, ev)
		if decisions[0].Outcome != OutcomeAdmitted || decisions[0].MatchBasis != MatchBasisIaCResourceDeclarationExact || decisions[0].RepositoryID != "repo:serverless-app" {
			t.Fatalf("lambda decision = %+v, want tier 3 iac_resource_declaration_exact", decisions[0])
		}
		// ECR target with same name "orders" must NOT match Lambda's IaC declaration.
		if decisions[1].Outcome != OutcomeUnresolved || len(decisions[1].EdgeRows()) != 0 {
			t.Fatalf("ecr decision = %+v, want unresolved (no cross-type IaC contamination)", decisions[1])
		}
	})

	t.Run("tier 4 zip lambda resolves via WorkloadInstance USES and rejects shared control repo", func(t *testing.T) {
		t.Parallel()
		target := makeLambdaTarget("workload-fn", "")
		ev := GraphEvidenceSnapshot{
			WorkloadUsesByResourceUID: map[string][]string{
				target.UID: {"repo:worker-app"},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:worker-app": {RepositoryID: "repo:worker-app"},
			},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisGitOpsWorkloadImageBridge || d.Confidence != 0.70 || d.RepositoryID != "repo:worker-app" {
			t.Fatalf("decision = %+v, want tier 4 gitops_workload_image_bridge", d)
		}

		// When the only candidate repo is a shared GitOps control repo (>=2 apps + >=2 BUILT_FROM repos) -> rejected_negative!
		ev.GitOpsRepoProfiles = map[string]GitOpsRepoProfile{
			"repo:worker-app": {
				RepositoryID:     "repo:worker-app",
				AppUIDs:          map[string]struct{}{"app-1": {}, "app-2": {}},
				BuiltFromRepoIDs: map[string]struct{}{"repo:svc-a": {}, "repo:svc-b": {}},
			},
		}
		dShared := Correlate([]TargetResource{target}, nil, ev)[0]
		if dShared.Outcome != OutcomeRejectedNegative || dShared.Reason != string(RejectionReasonSharedGitOpsRepo) || len(dShared.EdgeRows()) != 0 {
			t.Fatalf("shared control repo decision = %+v, want rejected_negative shared_gitops_repo", dShared)
		}
	})
}

func TestCorrelateFailsClosedOnTruncatedEvidenceAndMissingGitOpsProfile(t *testing.T) {
	t.Parallel()

	t.Run("truncated workflow lookup emits zero workflow-backed edges", func(t *testing.T) {
		t.Parallel()
		ecr := makeECRTarget("team/orders")
		containerLambda := makeLambdaTarget("orders-fn", testECRHost+"/team/orders:v1")
		wf := []pgownership.WorkflowImageRecord{
			{RepositoryID: "repo:orders", ImageRef: testECRHost + "/team/orders:v1", CommandKind: "docker_push", EvidenceClass: "workflow_image_ref"},
		}
		ev := GraphEvidenceSnapshot{
			Truncated: GraphEvidenceTruncation{WorkflowLookup: true},
		}
		decisions := Correlate([]TargetResource{ecr, containerLambda}, wf, ev)
		for _, d := range decisions {
			if d.Outcome != OutcomeRejectedNegative || d.Reason != string(RejectionReasonLookupTruncated) || len(d.EdgeRows()) != 0 {
				t.Fatalf("decision = %+v, want rejected_negative lookup_truncated with 0 edges", d)
			}
		}
	})

	t.Run("truncated graph legs fail closed per tier", func(t *testing.T) {
		t.Parallel()
		ecr := makeECRTarget("team/orders")
		dOCI := Correlate([]TargetResource{ecr}, nil, GraphEvidenceSnapshot{
			OCIRepoBuiltFrom: map[string][]string{ecr.OCIRepoUID: {"repo:orders"}},
			Truncated:        GraphEvidenceTruncation{OCIRepoBuiltFrom: true},
		})[0]
		if dOCI.Outcome != OutcomeRejectedNegative || dOCI.Reason != string(RejectionReasonLookupTruncated) {
			t.Fatalf("truncated OCIRepoBuiltFrom = %+v, want lookup_truncated", dOCI)
		}

		dIaC := Correlate([]TargetResource{ecr}, nil, GraphEvidenceSnapshot{
			IaCByResourceUID: map[string][]IaCDeclaration{ecr.UID: {{RepositoryID: "repo:orders"}}},
			Truncated:        GraphEvidenceTruncation{IaCByMatchName: true},
		})[0]
		if dIaC.Outcome != OutcomeRejectedNegative || dIaC.Reason != string(RejectionReasonLookupTruncated) {
			t.Fatalf("truncated IaC = %+v, want lookup_truncated", dIaC)
		}

		lambda := makeLambdaTarget("orders-fn", testECRHost+"/team/orders:v1")
		dLambda := Correlate([]TargetResource{lambda}, nil, GraphEvidenceSnapshot{
			LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{lambda.UID: {{LambdaUID: lambda.UID, RepositoryID: "repo:orders"}}},
			Truncated:       GraphEvidenceTruncation{LambdaBuiltFrom: true},
		})[0]
		if dLambda.Outcome != OutcomeRejectedNegative || dLambda.Reason != string(RejectionReasonLookupTruncated) {
			t.Fatalf("truncated LambdaBuiltFrom = %+v, want lookup_truncated", dLambda)
		}
	})

	t.Run("missing or truncated GitOps repo profile fails closed", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/gitops-app")
		evMissing := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {{OCIRepoUID: target.OCIRepoUID, AppUID: "app-1", RepositoryID: "repo:dedicated"}},
			},
			// Intentionally absent from GitOpsRepoProfiles -> must fail closed!
		}
		dMissing := Correlate([]TargetResource{target}, nil, evMissing)[0]
		if dMissing.Outcome != OutcomeRejectedNegative || dMissing.Reason != string(RejectionReasonLookupTruncated) || len(dMissing.EdgeRows()) != 0 {
			t.Fatalf("missing profile decision = %+v, want rejected_negative lookup_truncated", dMissing)
		}

		evTrunc := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-1", RepositoryID: "repo:dedicated"},
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-2", RepositoryID: "repo:noisy"},
				},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:dedicated": {RepositoryID: "repo:dedicated"},
				"repo:noisy":     {RepositoryID: "repo:noisy", Truncated: true},
			},
		}
		dTrunc := Correlate([]TargetResource{target}, nil, evTrunc)[0]
		if dTrunc.Outcome != OutcomeRejectedNegative || dTrunc.Reason != string(RejectionReasonLookupTruncated) || len(dTrunc.EdgeRows()) != 0 {
			t.Fatalf("truncated profile decision = %+v, want rejected_negative lookup_truncated", dTrunc)
		}
	})
}

func TestCorrelateEdgeBranchesAndDeterminism(t *testing.T) {
	t.Parallel()

	t.Run("ECR tier4 fails closed when either GitOpsECRBridges or WorkloadUses alone is truncated", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/orders")
		evGitOpsOnly := GraphEvidenceSnapshot{
			Truncated: GraphEvidenceTruncation{GitOpsECRBridges: true},
		}
		dGitOps := Correlate([]TargetResource{target}, nil, evGitOpsOnly)[0]
		if dGitOps.Outcome != OutcomeRejectedNegative || dGitOps.Reason != string(RejectionReasonLookupTruncated) {
			t.Fatalf("GitOpsECRBridges-only truncated = %+v, want lookup_truncated", dGitOps)
		}

		evWorkloadOnly := GraphEvidenceSnapshot{
			Truncated: GraphEvidenceTruncation{WorkloadUses: true},
		}
		dWorkload := Correlate([]TargetResource{target}, nil, evWorkloadOnly)[0]
		if dWorkload.Outcome != OutcomeRejectedNegative || dWorkload.Reason != string(RejectionReasonLookupTruncated) {
			t.Fatalf("WorkloadUses-only truncated = %+v, want lookup_truncated", dWorkload)
		}
	})

	t.Run("non-admitted ECR tier3 decision does not set MirrorOCIUID", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/ambig-iac")
		ev := GraphEvidenceSnapshot{
			ExistingOCIRepoUIDs: map[string]struct{}{target.OCIRepoUID: {}},
			IaCByResourceUID: map[string][]IaCDeclaration{
				target.UID: {
					{RepositoryID: "repo:a", MatchKey: target.ARN},
					{RepositoryID: "repo:b", MatchKey: target.ARN},
				},
			},
		}
		d := Correlate([]TargetResource{target}, nil, ev)[0]
		if d.Outcome != OutcomeAmbiguous || d.MirrorOCIUID != "" {
			t.Fatalf("ambiguous tier3 decision = %+v, want OutcomeAmbiguous with empty MirrorOCIUID", d)
		}
	})

	t.Run("lambda tier1 admits link with empty ImageRepositoryID and picks deterministic smallest match key", func(t *testing.T) {
		t.Parallel()
		target := makeLambdaTarget("orders-fn", testECRHost+"/team/orders:v1")
		evDesc := GraphEvidenceSnapshot{
			LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{
				target.UID: {
					{LambdaUID: target.UID, ImageDigest: "sha256:zzz", ImageRepositoryID: "", RepositoryID: "repo:orders"},
					{LambdaUID: target.UID, ImageDigest: "sha256:aaa", ImageRepositoryID: "", RepositoryID: "repo:orders"},
				},
			},
		}
		dDesc := Correlate([]TargetResource{target}, nil, evDesc)[0]
		if dDesc.Outcome != OutcomeAdmitted || dDesc.RepositoryID != "repo:orders" || dDesc.MatchKey != "sha256:aaa" {
			t.Fatalf("descending links decision = %+v, want admitted repo:orders MatchKey=sha256:aaa", dDesc)
		}

		evAsc := GraphEvidenceSnapshot{
			LambdaBuiltFrom: map[string][]LambdaImageBuiltFrom{
				target.UID: {
					{LambdaUID: target.UID, ImageDigest: "sha256:aaa", ImageRepositoryID: "", RepositoryID: "repo:orders"},
					{LambdaUID: target.UID, ImageDigest: "sha256:zzz", ImageRepositoryID: "", RepositoryID: "repo:orders"},
				},
			},
		}
		dAsc := Correlate([]TargetResource{target}, nil, evAsc)[0]
		if dAsc.Outcome != OutcomeAdmitted || dAsc.RepositoryID != "repo:orders" || dAsc.MatchKey != "sha256:aaa" {
			t.Fatalf("ascending links decision = %+v, want admitted repo:orders MatchKey=sha256:aaa", dAsc)
		}
	})

	t.Run("tier4 admits dedicated repo alongside shared GitOps repo, marks 2 dedicated repos ambiguous, and ignores blank candidates", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/gitops-mix")
		evMixed := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-shared", RepositoryID: "repo:shared-gitops"},
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-dedicated", RepositoryID: "repo:dedicated-app"},
				},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:shared-gitops": {
					RepositoryID:   "repo:shared-gitops",
					AppUIDs:        map[string]struct{}{"a1": {}, "a2": {}},
					PrivateECRKeys: map[string]struct{}{"123456789012.dkr.ecr.us-east-1.amazonaws.com/a": {}, "123456789012.dkr.ecr.us-east-1.amazonaws.com/b": {}},
				},
				"repo:dedicated-app": {
					RepositoryID: "repo:dedicated-app",
					AppUIDs:      map[string]struct{}{"app-dedicated": {}},
				},
			},
		}
		dMixed := Correlate([]TargetResource{target}, nil, evMixed)[0]
		if dMixed.Outcome != OutcomeAdmitted || dMixed.RepositoryID != "repo:dedicated-app" || dMixed.MatchBasis != MatchBasisGitOpsWorkloadImageBridge {
			t.Fatalf("mixed shared+dedicated tier4 = %+v, want admitted repo:dedicated-app", dMixed)
		}

		evAmbig := GraphEvidenceSnapshot{
			GitOpsECRBridges: map[string][]GitOpsImageBridge{
				target.OCIRepoUID: {
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-1", RepositoryID: "repo:dedicated-a"},
					{OCIRepoUID: target.OCIRepoUID, AppUID: "app-2", RepositoryID: "repo:dedicated-b"},
				},
			},
			GitOpsRepoProfiles: map[string]GitOpsRepoProfile{
				"repo:dedicated-a": {RepositoryID: "repo:dedicated-a", AppUIDs: map[string]struct{}{"app-1": {}}},
				"repo:dedicated-b": {RepositoryID: "repo:dedicated-b", AppUIDs: map[string]struct{}{"app-2": {}}},
			},
		}
		dAmbig := Correlate([]TargetResource{target}, nil, evAmbig)[0]
		if dAmbig.Outcome != OutcomeAmbiguous || dAmbig.Reason != "tier4_multiple_gitops_repos" {
			t.Fatalf("multi-dedicated tier4 = %+v, want OutcomeAmbiguous tier4_multiple_gitops_repos", dAmbig)
		}
	})

	t.Run("ECR tier1 multi-repo with matching tier2 single-repo is cross_tier_conflict", func(t *testing.T) {
		t.Parallel()
		target := makeECRTarget("team/multi-wf")
		wf := []pgownership.WorkflowImageRecord{
			{RepositoryID: "repo:a", ImageRef: testECRHost + "/team/multi-wf:v1", CommandKind: "docker_push", EvidenceClass: "workflow_image_ref"},
			{RepositoryID: "repo:b", ImageRef: testECRHost + "/team/multi-wf:v2", CommandKind: "docker_push", EvidenceClass: "workflow_image_ref"},
		}
		ev := GraphEvidenceSnapshot{
			OCIRepoBuiltFrom: map[string][]string{target.OCIRepoUID: {"repo:a"}},
		}
		d := Correlate([]TargetResource{target}, wf, ev)[0]
		if d.Outcome != OutcomeAmbiguous || d.Reason != "cross_tier_conflict" {
			t.Fatalf("multi-tier1 + matching single-tier2 = %+v, want OutcomeAmbiguous cross_tier_conflict", d)
		}
	})
}
