// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"slices"
	"testing"
)

func TestGitOpsAffinityHelpers(t *testing.T) {
	t.Parallel()

	t.Run("clusterIDFromDestinationName", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			in   string
			want string
		}{
			{"", ""},
			{"   ", ""},
			{"in-cluster", ""},
			{"IN-CLUSTER", ""},
			{"spoke-a-dev", "spoke-a-dev"},
			{"arn:aws:eks:us-east-1:111122223333:cluster/spoke-a-dev", "spoke-a-dev"},
		}
		for _, tc := range cases {
			if got := clusterIDFromDestinationName(tc.in); got != tc.want {
				t.Fatalf("clusterIDFromDestinationName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("inferExternalServerClusters skips blank and in-cluster servers", func(t *testing.T) {
		t.Parallel()
		candidates := map[string]ArgoApplicationIdentity{
			"app-blank": {
				UID:                  "app-blank",
				DestinationServer:    "",
				DestinationClusterID: "hub-qa",
			},
			"app-incluster": {
				UID:                  "app-incluster",
				DestinationServer:    "https://kubernetes.default.svc",
				DestinationClusterID: "hub-qa",
			},
			"app-ext": {
				UID:               "app-ext",
				DestinationServer: "https://EXT-A.eks.example.com/",
				DestinationName:   "arn:aws:eks:us-east-1:111122223333:cluster/spoke-a-dev",
			},
		}
		got := inferExternalServerClusters(candidates, []string{"app-blank", "app-ext", "app-incluster"})
		if len(got) != 1 || got["https://ext-a.eks.example.com"] != "spoke-a-dev" {
			t.Fatalf("inferExternalServerClusters = %v, want single spoke-a-dev entry", got)
		}
	})

	t.Run("collectKnownClusterIDs omits blanks and sorts longest first", func(t *testing.T) {
		t.Parallel()
		candidates := map[string]ArgoApplicationIdentity{
			"app-1": {
				UID:                  "app-1",
				ClusterID:            "dev",
				DestinationClusterID: "",
				DestinationName:      "in-cluster",
			},
			"app-2": {
				UID:             "app-2",
				ClusterID:       "spoke-b-dev",
				DestinationName: "spoke-a-dev",
			},
		}
		workloads := []WorkloadIdentity{{ClusterID: ""}}
		got := collectKnownClusterIDs(candidates, []string{"app-1", "app-2"}, workloads)
		want := []string{"spoke-a-dev", "spoke-b-dev", "dev"}
		if !slices.Equal(got, want) {
			t.Fatalf("collectKnownClusterIDs = %v, want %v", got, want)
		}
	})

	t.Run("extractClusterEnvironment handles repeated same env and rejects conflicts", func(t *testing.T) {
		t.Parallel()
		if env, ok := extractClusterEnvironment("spoke-dev-development"); !ok || env != "dev" {
			t.Fatalf("extractClusterEnvironment(repeated dev) = (%q, %v), want (dev, true)", env, ok)
		}
		if env, ok := extractClusterEnvironment("spoke-dev-qa"); ok || env != "" {
			t.Fatalf("extractClusterEnvironment(conflict) = (%q, %v), want ('', false)", env, ok)
		}
		if env, ok := extractClusterEnvironment("cluster-alpha"); ok || env != "" {
			t.Fatalf("extractClusterEnvironment(none) = (%q, %v), want ('', false)", env, ok)
		}
	})

	t.Run("trailingEnvToken handles empty and delimiter-only names", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{"", "---", "___", "api-node"} {
			if env, ok := trailingEnvToken(raw); ok || env != "" {
				t.Fatalf("trailingEnvToken(%q) = (%q, %v), want ('', false)", raw, env, ok)
			}
		}
		if env, ok := trailingEnvToken("api-node-qa"); !ok || env != "qa" {
			t.Fatalf("trailingEnvToken(api-node-qa) = (%q, %v), want (qa, true)", env, ok)
		}
	})

	t.Run("resolveArgoSyncs ignores empty destination name and empty workload cluster on explicit check", func(t *testing.T) {
		t.Parallel()
		snap := Snapshot{
			Bridge: BridgeInputs{
				Workloads: []WorkloadIdentity{
					{
						UID:        "wl-no-cluster",
						ClusterID:  "",
						Name:       "svc",
						ArgoName:   "svc-app",
						ArgoMethod: resolutionArgoTracking,
					},
					{
						UID:        "wl-spoke-a",
						ClusterID:  "spoke-a-dev",
						Name:       "svc2",
						ArgoName:   "svc2-app",
						ArgoMethod: resolutionArgoTracking,
					},
				},
				ArgoApps: []ArgoApplicationIdentity{
					{
						UID:               "app-empty-dest",
						ClusterID:         "hub-qa",
						Name:              "svc-app",
						DestinationServer: "https://other.eks.example.com",
						DestinationName:   "",
					},
					{
						UID:               "app-incluster-dest",
						ClusterID:         "hub-qa",
						Name:              "svc2-app",
						DestinationServer: "https://kubernetes.default.svc",
						DestinationName:   "in-cluster",
					},
				},
			},
		}
		set := &bridgeSet{
			rows:    map[bridgeKey]map[string]any{},
			skipped: map[string]int{},
		}
		if _, _, err := resolveArgoSyncs(t.Context(), &fakeLookup{}, snap, set); err != nil {
			t.Fatalf("resolveArgoSyncs error: %v", err)
		}
		if len(set.rows) != 1 {
			t.Fatalf("rows = %v, want 1 cross-cluster match for wl-no-cluster and zero match for in-cluster spoke app", set.rows)
		}
		for _, row := range set.rows {
			if row["source_uid"] != "app-empty-dest" || row["resolution_method"] != resolutionArgoTrackingCrossCluster {
				t.Fatalf("row = %v, want source_uid=app-empty-dest method=%s", row, resolutionArgoTrackingCrossCluster)
			}
		}
	})
}
