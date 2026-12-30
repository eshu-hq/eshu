// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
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

	t.Run("longest-first cluster suffix and hostname matching handles short cluster IDs without false rejects or admissions", func(t *testing.T) {
		t.Parallel()
		known := []string{"spoke-a-dev", "spoke-b-dev", "dev"}
		// Valid app "payments-dev" and host "api-dev.eks.example.com" / "dev-api.eks.example.com"
		// targeting spoke-a-dev must NOT be falsely rejected by subordinate cluster ID "dev".
		for _, tc := range []struct {
			name string
			app  ArgoApplicationIdentity
		}{
			{"app-suffix-dev", ArgoApplicationIdentity{Name: "payments-dev", DestinationServer: "https://11111.eks.example.com"}},
			{"host-suffix-dev", ArgoApplicationIdentity{Name: "payments", DestinationServer: "https://api-dev.eks.example.com"}},
			{"host-prefix-dev", ArgoApplicationIdentity{Name: "payments", DestinationServer: "https://dev-api.eks.example.com"}},
		} {
			if !externalAppCompatibleWithCluster(tc.app, "spoke-a-dev", nil, known) {
				t.Fatalf("%s: expected spoke-a-dev compatibility, got false", tc.name)
			}
		}
		// Foreign app "payments-spoke-a-dev" and host "spoke-a-dev.eks.example.com" /
		// "api-spoke-a-dev.eks.example.com" targeting cluster "dev" MUST be rejected
		// because longest match is "spoke-a-dev", not "dev".
		for _, tc := range []struct {
			name string
			app  ArgoApplicationIdentity
		}{
			{"app-spoke-a-dev-on-dev", ArgoApplicationIdentity{Name: "payments-spoke-a-dev", DestinationServer: "https://11111.eks.example.com"}},
			{"host-spoke-a-dev-on-dev", ArgoApplicationIdentity{Name: "payments", DestinationServer: "https://spoke-a-dev.eks.example.com"}},
			{"host-api-spoke-a-dev-on-dev", ArgoApplicationIdentity{Name: "payments", DestinationServer: "https://api-spoke-a-dev.eks.example.com"}},
		} {
			if externalAppCompatibleWithCluster(tc.app, "dev", nil, known) {
				t.Fatalf("%s: expected rejection on cluster dev when longest match is spoke-a-dev", tc.name)
			}
		}
	})

	t.Run("generic service-name suffixes test/preview/sandbox are not falsely rejected while deployment-tier mismatches reject", func(t *testing.T) {
		t.Parallel()
		for _, generic := range []string{"payments-test", "payments-preview", "payments-sandbox"} {
			app := ArgoApplicationIdentity{Name: generic, DestinationServer: "https://22222.eks.example.com"}
			if !externalAppCompatibleWithCluster(app, "spoke-b-qa", nil, []string{"spoke-a-dev", "spoke-b-qa"}) {
				t.Fatalf("generic suffix app %q should remain compatible with spoke-b-qa", generic)
			}
		}
		for _, foreign := range []string{"payments-dev", "payments-prod", "payments-stage"} {
			app := ArgoApplicationIdentity{Name: foreign, DestinationServer: "https://22222.eks.example.com"}
			if externalAppCompatibleWithCluster(app, "spoke-b-qa", nil, []string{"spoke-b-qa", "dev"}) {
				t.Fatalf("deployment-tier mismatch app %q should be rejected for spoke-b-qa", foreign)
			}
		}
		// Non-trailing deployment-tier cluster conflicts in server hostnames must reject
		// even when "prod" is a short cluster ID in knownClusters, including when
		// the target cluster ID carries no recognized environment token.
		for _, hostURL := range []string{"https://prod-api.eks.example.com", "https://api.prod.eks.example.com"} {
			app := ArgoApplicationIdentity{Name: "payments", DestinationServer: hostURL}
			if externalAppCompatibleWithCluster(app, "spoke-b-qa", nil, []string{"spoke-b-qa", "prod"}) {
				t.Fatalf("deployment-tier host %q should be rejected for spoke-b-qa when prod is in knownClusters", hostURL)
			}
			if externalAppCompatibleWithCluster(app, "cluster-alpha", nil, []string{"cluster-alpha", "prod"}) {
				t.Fatalf("deployment-tier host %q should be rejected for envless cluster-alpha when prod is in knownClusters", hostURL)
			}
		}
		if externalAppCompatibleWithCluster(ArgoApplicationIdentity{Name: "payments-prod", DestinationServer: "https://22222.eks.example.com"}, "cluster-alpha", nil, []string{"cluster-alpha", "prod"}) {
			t.Fatal("payments-prod should be rejected for envless cluster-alpha when prod is in knownClusters")
		}
	})

	t.Run("spoke-b-qa observing shared-svc alone still infers external server cluster from non-wanted active apps", func(t *testing.T) {
		t.Parallel()
		hubApps := []facts.Envelope{
			// Not in wantedNames when spoke-b-qa only observes shared-svc,
			// but shares https://11111.gr7.us-east-1.eks.amazonaws.com and
			// carries explicit destination_name spoke-a-dev.
			argoAppInCluster(t, "hub-qa", "app-api-svc-dev", "argocd", "api-svc",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
					"destination_name":   "spoke-a-dev",
				}),
			argoAppInCluster(t, "hub-qa", "app-shared-dev-only", "argocd", "shared-svc",
				argoApplicationsGVR, "https://github.com/acme/gitops-config.git", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				}),
		}
		spokeBOnlyShared := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "dep-shared-qa", "shared-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "shared-svc:apps/Deployment:payments/shared-svc"}, nil),
		)
		gotQA := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeBOnlyShared)
		if len(gotQA.Rows) != 0 || gotQA.Skipped[skipUnresolved] != 1 {
			t.Fatalf("spoke-b-qa alone rows=%v skipped=%v, want 0 rows and 1 unresolved", gotQA.Rows, gotQA.Skipped)
		}

		spokeAOnlyShared := build(t,
			trackedPodInCluster(t, "spoke-a-dev", "dep-shared-dev", "shared-svc",
				map[string]any{"argocd.argoproj.io/tracking-id": "shared-svc:apps/Deployment:payments/shared-svc"}, nil),
		)
		gotDev := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeAOnlyShared)
		assertBridges(t, gotDev,
			wantBridge{relSyncsResource, "app-shared-dev-only", "dep-shared-dev", resolutionArgoTrackingCrossCluster},
		)
	})

	t.Run("hub workload never treats same-cluster hub app targeting external spoke URL as explicit same-cluster match", func(t *testing.T) {
		t.Parallel()
		snap := build(t,
			argoAppInCluster(t, "hub-qa", "app-spoke-ext", "argocd", "payments-spoke-a-dev",
				argoApplicationsGVR, "", map[string]any{
					"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				}),
			trackedPodInCluster(t, "hub-qa", "w-hub-stale", "payments",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments-spoke-a-dev:apps/Deployment:payments/payments"}, nil),
		)
		got := resolve(t, &fakeLookup{}, snap)
		if len(got.Rows) != 0 || got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("hub workload rows=%v skipped=%v, want 0 rows and 1 unresolved for external spoke app", got.Rows, got.Skipped)
		}
	})

	t.Run("unresolvedExternalServers skips apps with explicit destination cluster or name", func(t *testing.T) {
		t.Parallel()
		candidates := map[string]ArgoApplicationIdentity{
			"app-dest-id": {
				UID:                  "app-dest-id",
				DestinationServer:    "https://11111.eks.example.com",
				DestinationClusterID: "spoke-a-dev",
			},
			"app-dest-name": {
				UID:               "app-dest-name",
				DestinationServer: "https://22222.eks.example.com",
				DestinationName:   "spoke-b-qa",
			},
			"app-incluster": {
				UID:               "app-incluster",
				DestinationServer: "https://kubernetes.default.svc",
			},
			"app-unresolved": {
				UID:               "app-unresolved",
				DestinationServer: "https://33333.EKS.EXAMPLE.COM/",
			},
		}
		got := unresolvedExternalServers(candidates, []string{"app-dest-id", "app-dest-name", "app-incluster", "app-unresolved"})
		want := []string{"https://33333.eks.example.com"}
		if !slices.Equal(got, want) {
			t.Fatalf("unresolvedExternalServers = %v, want %v", got, want)
		}
	})
}
