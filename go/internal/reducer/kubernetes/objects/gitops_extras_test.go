// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

func TestIsInClusterDestinationServer(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"https://kubernetes.default.svc":                      true,
		"https://kubernetes.default.svc/":                     true,
		"https://kubernetes.default.svc:443":                  true,
		"https://kubernetes.default.svc:443/":                 true,
		"https://kubernetes.default.svc.cluster.local":        true,
		"https://kubernetes.default.svc.cluster.local:443/":   true,
		"HTTPS://KUBERNETES.DEFAULT.SVC":                      true,
		"https://user:pass@kubernetes.default.svc?token=leak": true,
		"http://kubernetes.default.svc":                       false,
		"https://kubernetes.default.svc:6443":                 false,
		"https://kubernetes.default.svc/api":                  false,
		"https://kubernetes.default.svc:":                     false,
		"https://kubernetes.default.svc.evil.com":             false,
		"https://12345.gr7.us-east-1.eks.amazonaws.com":       false,
		"kubernetes.default.svc":                              false,
		"":                                                    false,
		"https://kubernetes.default.svc/path?token=abc":       false,
		"unparseable://[::1":                                  false,
	}
	for raw, want := range cases {
		if got := IsInClusterDestinationServer(raw); got != want {
			t.Errorf("IsInClusterDestinationServer(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestExtractGitOpsExtrasDestinationPriorityAndURLStripping(t *testing.T) {
	t.Parallel()
	decodeExtras := func(t *testing.T, payload map[string]any) GitOpsExtras {
		t.Helper()
		env := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-app", payload)
		app, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
		if err != nil {
			t.Fatalf("DecodeKubernetesLiveGitOpsApplication: %v", err)
		}
		return ExtractGitOpsExtras(app)
	}

	t.Run("explicit destination_cluster_id wins over in-cluster and external servers", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":              "app-1",
			"cluster_id":             "hub",
			"destination_server":     "https://kubernetes.default.svc",
			"destination_name":       "in-cluster",
			"destination_cluster_id": "  spoke-a  ",
		})
		if got.DestinationClusterID != "spoke-a" {
			t.Fatalf("DestinationClusterID = %q, want spoke-a", got.DestinationClusterID)
		}
	})

	t.Run("in-cluster destination_server derives app cluster_id", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":          "app-2",
			"cluster_id":         "hub",
			"destination_server": "https://kubernetes.default.svc.cluster.local:443/",
		})
		if got.DestinationClusterID != "hub" {
			t.Fatalf("DestinationClusterID = %q, want hub", got.DestinationClusterID)
		}
		if got.DestinationServer != "https://kubernetes.default.svc.cluster.local:443/" {
			t.Fatalf("DestinationServer = %q", got.DestinationServer)
		}
	})

	t.Run("in-cluster destination_name derives app cluster_id case-insensitively", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":        "app-3",
			"cluster_id":       "hub",
			"destination_name": " IN-CLUSTER ",
		})
		if got.DestinationClusterID != "hub" {
			t.Fatalf("DestinationClusterID = %q, want hub", got.DestinationClusterID)
		}
		if got.DestinationName != "IN-CLUSTER" {
			t.Fatalf("DestinationName = %q, want IN-CLUSTER", got.DestinationName)
		}
	})

	t.Run("external destination_server leaves DestinationClusterID empty", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":          "app-4",
			"cluster_id":         "hub",
			"destination_server": "https://user:secret@12345.gr7.us-east-1.eks.amazonaws.com?token=abc",
			"destination_name":   "spoke-prod",
		})
		if got.DestinationClusterID != "" {
			t.Fatalf("DestinationClusterID = %q, want empty (never guess from external server)", got.DestinationClusterID)
		}
		if got.DestinationServer != "https://12345.gr7.us-east-1.eks.amazonaws.com" {
			t.Fatalf("DestinationServer = %q, want credentials stripped", got.DestinationServer)
		}
		if got.DestinationName != "spoke-prod" {
			t.Fatalf("DestinationName = %q, want spoke-prod", got.DestinationName)
		}
	})

	t.Run("single repo_url alone populates SourceRepoURLs", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":  "app-single",
			"cluster_id": "hub",
			"repo_url":   "https://github.com/acme/only.git",
		})
		want := []string{"https://github.com/acme/only.git"}
		if !reflect.DeepEqual(got.SourceRepoURLs, want) {
			t.Fatalf("SourceRepoURLs = %v, want %v: the top-level repo_url must not need sources or source_repo_urls to count", got.SourceRepoURLs, want)
		}
		if len(got.Sources) != 0 {
			t.Fatalf("Sources = %v, want empty", got.Sources)
		}
	})

	t.Run("multi-source repo URLs are stripped, deduplicated, sorted, and allowlisted", func(t *testing.T) {
		got := decodeExtras(t, map[string]any{
			"object_id":  "app-5",
			"cluster_id": "hub",
			"repo_url":   "https://tok:pass@github.com/acme/values.git?private_token=x",
			"sources": []any{
				map[string]any{
					"repo_url":        "https://user:pw@github.com/acme/charts.git#frag",
					"path":            "charts/api",
					"chart":           "api",
					"target_revision": "1.2.3",
					"ref":             "values",
					"helm":            map[string]any{"values": "secret-val"},
					"secret_token":    "SHOULD_NOT_PASS",
				},
				map[string]any{
					"repo_url": "git@github.com:acme/values.git",
					"path":     "env/prod",
				},
				map[string]any{
					// Fail-closed malformed credential URL must be dropped.
					"repo_url": "github.com/acme/bad?token=leak",
				},
			},
			"source_repo_urls": []any{
				"https://github.com/acme/values.git",
				"https://github.com/acme/extra.git?token=drop",
				"schemeless.example.com/org/repo;token=drop",
			},
		})
		wantURLs := []string{
			"git@github.com:acme/values.git",
			"https://github.com/acme/charts.git",
			"https://github.com/acme/extra.git",
			"https://github.com/acme/values.git",
		}
		if !reflect.DeepEqual(got.SourceRepoURLs, wantURLs) {
			t.Fatalf("SourceRepoURLs = %v, want %v", got.SourceRepoURLs, wantURLs)
		}
		wantSources := []map[string]any{
			{
				"repo_url":        "https://github.com/acme/charts.git",
				"path":            "charts/api",
				"chart":           "api",
				"target_revision": "1.2.3",
				"ref":             "values",
			},
			{
				"repo_url": "git@github.com:acme/values.git",
				"path":     "env/prod",
			},
		}
		if !reflect.DeepEqual(got.Sources, wantSources) {
			t.Fatalf("Sources = %#v, want %#v", got.Sources, wantSources)
		}
	})
}

// TestExtractGitOpsExtrasFromFactschemaRoundTrip proves the typed
// multi-source and destination fields survive a real
// factschema Encode -> schemadecode Decode round-trip and drive
// ExtractGitOpsExtras without any raw payload reads.
func TestExtractGitOpsExtrasFromFactschemaRoundTrip(t *testing.T) {
	t.Parallel()

	clusterID := "hub"
	repoURL := "https://tok:pass@github.com/acme/values.git?private_token=x"
	destServer := "https://12345.gr7.us-east-1.eks.amazonaws.com"
	destName := " spoke-prod "
	destClusterID := " spoke-a "
	want := kuberneteslivev1.GitOpsApplication{
		ObjectID:             "app-roundtrip",
		ClusterID:            &clusterID,
		RepoURL:              &repoURL,
		DestinationServer:    &destServer,
		DestinationName:      &destName,
		DestinationClusterID: &destClusterID,
		Sources: []kuberneteslivev1.GitOpsSource{
			{
				RepoURL:        "https://user:pw@github.com/acme/charts.git#frag",
				Path:           " charts/api ",
				Chart:          "api",
				TargetRevision: "1.2.3",
				Ref:            "values",
			},
			{RepoURL: "git@github.com:acme/values.git", Path: "env/prod"},
		},
		SourceRepoURLs: []string{
			"https://github.com/acme/values.git",
			"https://github.com/acme/extra.git?token=drop",
		},
	}
	payload, err := factschema.EncodeKubernetesLiveGitOpsApplication(want)
	if err != nil {
		t.Fatalf("EncodeKubernetesLiveGitOpsApplication: %v", err)
	}
	env := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-roundtrip", payload)
	decoded, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
	if err != nil {
		t.Fatalf("DecodeKubernetesLiveGitOpsApplication: %v", err)
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("decoded = %#v, want round-trip %#v", decoded, want)
	}

	got := ExtractGitOpsExtras(decoded)
	if got.DestinationName != "spoke-prod" || got.DestinationClusterID != "spoke-a" {
		t.Fatalf("destination = %q/%q, want trimmed spoke-prod/spoke-a", got.DestinationName, got.DestinationClusterID)
	}
	wantURLs := []string{
		"git@github.com:acme/values.git",
		"https://github.com/acme/charts.git",
		"https://github.com/acme/extra.git",
		"https://github.com/acme/values.git",
	}
	if !reflect.DeepEqual(got.SourceRepoURLs, wantURLs) {
		t.Fatalf("SourceRepoURLs = %v, want %v", got.SourceRepoURLs, wantURLs)
	}
	wantSources := []map[string]any{
		{
			"repo_url":        "https://github.com/acme/charts.git",
			"path":            "charts/api",
			"chart":           "api",
			"target_revision": "1.2.3",
			"ref":             "values",
		},
		{
			"repo_url": "git@github.com:acme/values.git",
			"path":     "env/prod",
		},
	}
	if !reflect.DeepEqual(got.Sources, wantSources) {
		t.Fatalf("Sources = %#v, want %#v", got.Sources, wantSources)
	}
}
