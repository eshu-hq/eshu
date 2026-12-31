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
		if _, err := resolveArgoSyncs(t.Context(), &fakeLookup{}, snap, set); err != nil {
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

	t.Run("region-suffixed destination_name matches base cluster without matching non-region suffixes", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			dest    string
			cluster string
			want    bool
		}{
			{"spoke-us-east-1", "spoke", true},
			{"spoke-eu-central-1", "spoke", true},
			{"spoke-us-gov-west-1", "spoke", true},
			{"spoke-us-iso-east-1", "spoke", true},
			{"spoke-us-isob-east-1", "spoke", true},
			{"spoke-eu-eusc-west-1", "spoke", true},
			{"spoke-ap-southeast-2", "spoke", true},
			// Environment-tiered or non-region suffixes must NEVER match base cluster.
			{"", "", false},
			{"", "spoke", false},
			{"spoke", "", false},
			{"spoke-us-prod-1", "spoke", false},
			{"spoke-eu-qa-1", "spoke", false},
			{"spoke-us-gov-prod-1", "spoke", false},
			{"spoke-us-prod-east-1", "spoke", false},
			{"spoke-us-east-west-1", "spoke", false},
			{"spoke-us-gov-west-1-extra", "spoke", false},
			{"spoke-xx-east-1", "spoke", false},
			{"spoke-us-east-", "spoke", false},
			{"spoke-us-east-a", "spoke", false},
			{"spoke-us-east-!", "spoke", false},
			{"spoke-a-dev", "spoke-a", false},
		} {
			if got := destinationNameMatchesCluster(tc.dest, tc.cluster); got != tc.want {
				t.Fatalf("destinationNameMatchesCluster(%q, %q) = %v, want %v", tc.dest, tc.cluster, got, tc.want)
			}
		}

		hubApps := []facts.Envelope{
			argoAppInCluster(t, "hub-prod", "app-qa-region", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa-us-east-1",
			}),
			argoAppInCluster(t, "hub-qa", "app-dev-region", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
				"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-a-dev-us-east-1",
			}),
			argoAppInCluster(t, "hub-qa", "app-nonregion-suffix", "argocd", "billing", argoApplicationsGVR, "https://github.com/acme/payments.git", map[string]any{
				"destination_server": "https://11111.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-a-dev",
			}),
		}
		spokeBSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-qa-payments", "payments",
				map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/payments"}, nil),
		)
		gotQA := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeBSnap)
		assertBridges(t, gotQA, wantBridge{relSyncsResource, "app-qa-region", "w-qa-payments", resolutionArgoTracking})

		// Non-region suffix "spoke-a-dev" must NEVER match cluster "spoke-a".
		spokeABaseSnap := build(t,
			trackedPodInCluster(t, "spoke-a", "w-base-billing", "billing",
				map[string]any{"argocd.argoproj.io/tracking-id": "billing:apps/Deployment:payments/billing"}, nil),
		)
		gotBase := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeABaseSnap)
		if len(gotBase.Rows) != 0 || gotBase.Skipped[skipUnresolved] != 1 {
			t.Fatalf("spoke-a base rows=%v skipped=%v, want 0 rows and 1 unresolved", gotBase.Rows, gotBase.Skipped)
		}
	})

	t.Run("compound cluster-env environment label enforces cluster affinity", func(t *testing.T) {
		t.Parallel()
		known := []string{"spoke-a-dev", "spoke-b-qa", "hub-qa"}
		devLabeled := ArgoApplicationIdentity{
			Name:              "api-svc",
			DestinationServer: "https://11111.gr7.us-east-1.eks.amazonaws.com",
			Labels:            map[string]string{"environment": "spoke-a-dev"},
		}
		if externalAppCompatibleWithCluster(devLabeled, "spoke-b-qa", nil, known) {
			t.Fatal("app with environment=spoke-a-dev must be rejected on spoke-b-qa")
		}
		if !externalAppCompatibleWithCluster(devLabeled, "spoke-a-dev", nil, known) {
			t.Fatal("app with environment=spoke-a-dev should be compatible with spoke-a-dev")
		}
		qaLabeled := ArgoApplicationIdentity{
			Name:              "api-svc",
			DestinationServer: "https://22222.gr7.us-east-1.eks.amazonaws.com",
			Labels:            map[string]string{"environment": "spoke-b-qa"},
		}
		if externalAppCompatibleWithCluster(qaLabeled, "hub-qa", nil, known) {
			t.Fatal("app with environment=spoke-b-qa must be rejected on hub-qa (same tier, different cluster)")
		}
		if !externalAppCompatibleWithCluster(qaLabeled, "spoke-b-qa", nil, known) {
			t.Fatal("app with environment=spoke-b-qa should be compatible with spoke-b-qa")
		}
		// Unseen compound cluster-env label must still reject a different same-tier cluster.
		unseenClusterQA := ArgoApplicationIdentity{
			Name:              "api-svc",
			DestinationServer: "https://44444.gr7.us-east-1.eks.amazonaws.com",
			Labels:            map[string]string{"environment": "spoke-c-qa"},
		}
		if externalAppCompatibleWithCluster(unseenClusterQA, "spoke-b-qa", nil, []string{"spoke-b-qa", "hub-prod"}) {
			t.Fatal("app with unseen compound environment=spoke-c-qa must be rejected on spoke-b-qa")
		}
		// Bare known env label takes precedence over compound environment label for env extraction.
		gotCluster, gotEnv := appLabelClusterAndEnv(map[string]string{
			"env":         "prod",
			"environment": "spoke-b-qa",
		}, known)
		if gotCluster != "spoke-b-qa" || gotEnv != "prod" {
			t.Fatalf("appLabelClusterAndEnv mixed labels = (%q, %q), want (spoke-b-qa, prod)", gotCluster, gotEnv)
		}
		// Empty argoName or empty targetCluster is treated as unconstrained.
		if !argoNameCompatibleWithCluster("", "spoke-b-qa", known) || !argoNameCompatibleWithCluster("payments", "", known) {
			t.Fatal("argoNameCompatibleWithCluster should return true when argoName or workloadCluster is empty")
		}
	})

	t.Run("spoke instance label binds when external hub app is affirmatively cluster-pinned and fails closed otherwise", func(t *testing.T) {
		t.Parallel()
		hubApps := []facts.Envelope{
			// Affirmatively pinned by -spoke-b-qa suffix.
			argoAppInCluster(t, "hub-prod", "app-suffix-qa", "argocd", "orders-spoke-b-qa", argoApplicationsGVR, "https://github.com/acme/orders.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
			}),
			// Affirmatively pinned by environment label matching spoke-b-qa.
			argoAppInCluster(t, "hub-prod", "app-label-qa", "argocd", "catalog", argoApplicationsGVR, "https://github.com/acme/catalog.git", map[string]any{
				"destination_server": "https://22222.gr7.us-east-1.eks.amazonaws.com",
				"labels":             map[string]any{"environment": "spoke-b-qa"},
			}),
			// Affirmatively pinned by inferred serverClusterMap (shares 33333 with explicit app).
			argoAppInCluster(t, "hub-prod", "app-anchor-qa", "argocd", "anchor", argoApplicationsGVR, "https://github.com/acme/anchor.git", map[string]any{
				"destination_server": "https://33333.gr7.us-east-1.eks.amazonaws.com",
				"destination_name":   "spoke-b-qa",
			}),
			argoAppInCluster(t, "hub-prod", "app-inferred-qa", "argocd", "search", argoApplicationsGVR, "https://github.com/acme/search.git", map[string]any{
				"destination_server": "https://33333.gr7.us-east-1.eks.amazonaws.com",
			}),
			// Unpinned opaque external URL: bare instance label MUST still fail closed.
			argoAppInCluster(t, "hub-prod", "app-opaque", "argocd", "opaque", argoApplicationsGVR, "https://github.com/acme/opaque.git", map[string]any{
				"destination_server": "https://99999.gr7.us-east-1.eks.amazonaws.com",
			}),
		}
		spokeSnap := build(t,
			trackedPodInCluster(t, "spoke-b-qa", "w-orders", "orders", nil, map[string]any{"app.kubernetes.io/instance": "orders-spoke-b-qa"}),
			trackedPodInCluster(t, "spoke-b-qa", "w-catalog", "catalog", nil, map[string]any{"app.kubernetes.io/instance": "catalog"}),
			trackedPodInCluster(t, "spoke-b-qa", "w-search", "search", nil, map[string]any{"app.kubernetes.io/instance": "search"}),
			trackedPodInCluster(t, "spoke-b-qa", "w-opaque", "opaque", nil, map[string]any{"app.kubernetes.io/instance": "opaque"}),
		)
		got := resolve(t, &fakeLookup{gitopsApps: hubApps}, spokeSnap)
		assertBridges(t, got,
			wantBridge{relSyncsResource, "app-inferred-qa", "w-search", resolutionArgoInstanceCrossCluster},
			wantBridge{relSyncsResource, "app-label-qa", "w-catalog", resolutionArgoInstanceCrossCluster},
			wantBridge{relSyncsResource, "app-suffix-qa", "w-orders", resolutionArgoInstanceCrossCluster},
		)
		if got.Skipped[skipUnresolved] != 1 {
			t.Fatalf("skipped = %v, want 1 unresolved for unpinned opaque external URL", got.Skipped)
		}
	})
}
