// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// kubernetesCorrelationEdgeBenchCorpus builds a realistic single-cluster
// generation: workloadCount live pod-template workloads, each running one image
// pinned by a distinct digest, plus the matching active OCI manifest source fact
// per digest (carrying both the registry/repository/digest the classifier reads
// and the descriptor_id the digest->uid join index reads). Every workload thus
// resolves to exactly one RUNS_IMAGE edge.
func kubernetesCorrelationEdgeBenchCorpus(workloadCount int) []facts.Envelope {
	envelopes := make([]facts.Envelope, 0, workloadCount*2)
	for i := 0; i < workloadCount; i++ {
		repo := fmt.Sprintf("team/svc-%d", i)
		digest := fmt.Sprintf("sha256:%064d", i)
		imageRef := testK8sRegistry + "/" + repo + "@" + digest
		desc := "oci-descriptor://" + testK8sRegistry + "/" + repo + "@" + digest
		envelopes = append(
			envelopes,
			podTemplateFact(
				fmt.Sprintf("pod-%d", i),
				fmt.Sprintf("svc-%d", i),
				fmt.Sprintf("uid-%d", i),
				[]string{imageRef},
				map[string]string{"app": fmt.Sprintf("svc-%d", i)},
				false,
			),
			k8sSourceManifestWithNode(fmt.Sprintf("oci-%d", i), testK8sRegistry, repo, digest, desc, false),
		)
	}
	return envelopes
}

// BenchmarkExtractKubernetesCorrelationEdgeRows measures the bounded reducer-side
// resolution: the pure classifier (O(W·C) over workloads and their containers)
// plus the O(M) digest->uid index build and O(1) per-edge source resolution. There
// is no per-edge graph round trip and no N+1 Cypher — the cost must scale linearly
// with the corpus, proving the Eshu-owned resolution path stays within the #805
// §5.1 bounded-join contract.
func BenchmarkExtractKubernetesCorrelationEdgeRows(b *testing.B) {
	const workloadCount = 5000
	envelopes := kubernetesCorrelationEdgeBenchCorpus(workloadCount)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, _, _, _ := ExtractKubernetesCorrelationEdgeRows(envelopes)
		if len(rows) != workloadCount {
			b.Fatalf("len(rows) = %d, want %d", len(rows), workloadCount)
		}
	}
}

// kubernetesCorrelationEdgeOwnedPodRollupBenchCorpus builds a realistic
// multi-tier ownership graph: deploymentCount Deployments -> deploymentCount
// ReplicaSets -> deploymentCount*podsPerDeployment owned Pods (total 5,000
// workloads for 1,000x1x3), linked by structural owner_reference relationships
// (4,000 edges) with matching active OCI source manifests. Deployments and
// ReplicaSets declare tag-only image refs; owned Pods carry CRI-resolved
// digests that propagate upward to their controllers.
func kubernetesCorrelationEdgeOwnedPodRollupBenchCorpus(
	deploymentCount, podsPerDeployment int,
) []facts.Envelope {
	totalWorkloads := deploymentCount * (2 + podsPerDeployment)
	totalRels := deploymentCount * (1 + podsPerDeployment)
	envelopes := make([]facts.Envelope, 0, totalWorkloads+totalRels+deploymentCount)

	for i := 0; i < deploymentCount; i++ {
		repo := fmt.Sprintf("team/svc-%d", i)
		digest := fmt.Sprintf("sha256:%064d", i)
		tagRef := testK8sRegistry + "/" + repo + ":v1.2.3"
		resolvedDigest := testK8sRegistry + "/" + repo + "@" + digest
		desc := "oci-descriptor://" + testK8sRegistry + "/" + repo + "@" + digest

		deployName := fmt.Sprintf("deploy-%d", i)
		rsName := fmt.Sprintf("rs-%d", i)

		envelopes = append(
			envelopes,
			testWorkloadPodTemplateFact(
				fmt.Sprintf("deploy-%d", i),
				"apps/v1/deployments",
				deployName,
				fmt.Sprintf("uid-deploy-%d", i),
				[]string{tagRef},
				nil,
				false,
			),
			testWorkloadPodTemplateFact(
				fmt.Sprintf("rs-%d", i),
				"apps/v1/replicasets",
				rsName,
				fmt.Sprintf("uid-rs-%d", i),
				[]string{tagRef},
				nil,
				false,
			),
			testWorkloadRelFact(
				fmt.Sprintf("rel-rs-deploy-%d", i),
				relKubernetesOwnerReference,
				"apps/v1/replicasets",
				rsName,
				"apps/v1/deployments",
				deployName,
				false,
			),
			k8sSourceManifestWithNode(fmt.Sprintf("oci-%d", i), testK8sRegistry, repo, digest, desc, false),
		)

		for p := 0; p < podsPerDeployment; p++ {
			podName := fmt.Sprintf("pod-%d-%d", i, p)
			envelopes = append(
				envelopes,
				testWorkloadPodTemplateFact(
					fmt.Sprintf("pod-%d-%d", i, p),
					"core/v1/pods",
					podName,
					fmt.Sprintf("uid-pod-%d-%d", i, p),
					[]string{tagRef},
					map[string]string{tagRef: resolvedDigest},
					false,
				),
				testWorkloadRelFact(
					fmt.Sprintf("rel-pod-rs-%d-%d", i, p),
					relKubernetesOwnerReference,
					"core/v1/pods",
					podName,
					"apps/v1/replicasets",
					rsName,
					false,
				),
			)
		}
	}
	return envelopes
}

// BenchmarkExtractKubernetesCorrelationEdgeRowsOwnedPodRollup measures the
// end-to-end bounded reducer-side extraction including upward owned-Pod CRI
// digest propagation over a 5,000-workload multi-tier ownership graph
// (1,000 Deployments -> 1,000 ReplicaSets -> 3,000 owned Pods, 4,000
// owner_reference edges, 1,000 active OCI manifests).
func BenchmarkExtractKubernetesCorrelationEdgeRowsOwnedPodRollup(b *testing.B) {
	const (
		deploymentCount   = 1000
		podsPerDeployment = 3
		wantTotalRows     = deploymentCount * (2 + podsPerDeployment) // 5,000
	)
	envelopes := kubernetesCorrelationEdgeOwnedPodRollupBenchCorpus(deploymentCount, podsPerDeployment)

	var lastRows []map[string]any
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, tally, quarantined, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
		if err != nil {
			b.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
		}
		if len(quarantined) != 0 {
			b.Fatalf("len(quarantined) = %d, want 0", len(quarantined))
		}
		if len(rows) != wantTotalRows {
			b.Fatalf("len(rows) = %d, want %d", len(rows), wantTotalRows)
		}
		if tally.materialized[joinModeOwnedPodCRIDigest] != deploymentCount*2 {
			b.Fatalf("materialized[%q] = %d, want %d", joinModeOwnedPodCRIDigest, tally.materialized[joinModeOwnedPodCRIDigest], deploymentCount*2)
		}
		lastRows = rows
	}
	b.StopTimer()

	if len(lastRows) == 0 {
		b.Fatal("expected non-empty extracted rows")
	}
	deployRows := 0
	for _, row := range lastRows {
		uid := payloadcore.AnyToString(row["workload_uid"])
		if strings.Contains(uid, "/apps/v1/deployments/") {
			deployRows++
			if got := payloadcore.AnyToString(row["resolution_mode"]); got != joinModeOwnedPodCRIDigest {
				b.Fatalf("deployment row %q resolution_mode = %q, want %q", uid, got, joinModeOwnedPodCRIDigest)
			}
		}
	}
	if deployRows != deploymentCount {
		b.Fatalf("deployment rows = %d, want %d", deployRows, deploymentCount)
	}
}
