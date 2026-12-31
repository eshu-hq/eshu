// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

type firstPartyConformanceSpec struct {
	name            string
	factKind        string
	keyAttr         string
	evidenceKey     string
	extraAttrs      map[string]any
	expectKind      string
	keyPrimary      string
	keySibling      string
	repoPrimary     string
	repoSibling     string
	deployPrimary   string
	deploySibling   string
	driftOrFindAttr string
	driftOrFindVal  string
}

func firstPartyConformanceSpecs() []firstPartyConformanceSpec {
	return []firstPartyConformanceSpec{
		{
			name: "dockerfile", factKind: "dockerfile", keyAttr: "correlation_key", evidenceKey: "image",
			expectKind: "edge", keyPrimary: "repo-a:service-a", keySibling: "repo-b:service-b",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "docker_compose", factKind: "docker_compose", keyAttr: "correlation_key", evidenceKey: "service",
			expectKind: "edge", keyPrimary: "repo-a:web", keySibling: "repo-b:worker",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "github_actions", factKind: "github_actions", keyAttr: "correlation_key", evidenceKey: "repository",
			expectKind: "edge", keyPrimary: "repo-a:api", keySibling: "repo-b:billing",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "jenkins", factKind: "jenkins", keyAttr: "correlation_key", evidenceKey: "repository",
			expectKind: "edge", keyPrimary: "repo-a:payments", keySibling: "repo-b:ledger",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "helm", factKind: "helm", keyAttr: "correlation_key", evidenceKey: "release",
			expectKind: "edge", keyPrimary: "repo-a:orders", keySibling: "repo-b:shipping",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "argocd", factKind: "argocd", keyAttr: "correlation_key", evidenceKey: "application",
			expectKind: "edge", keyPrimary: "repo-a:storefront", keySibling: "repo-b:catalog",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "kustomize", factKind: "kustomize", keyAttr: "correlation_key", evidenceKey: "resource",
			expectKind: "edge", keyPrimary: "repo-a:auth", keySibling: "repo-b:gateway",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "terraform_config", factKind: "terraform_config", keyAttr: "correlation_key", evidenceKey: "module",
			expectKind: "edge", keyPrimary: "repo-a:network", keySibling: "repo-b:database",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-infra-a", deploySibling: "repo-infra-b",
		},
		{
			name: "terragrunt", factKind: "terragrunt", keyAttr: "correlation_key", evidenceKey: "config_path",
			expectKind: "edge", keyPrimary: "repo-a:live-prod", keySibling: "repo-b:live-stage",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-infra-a", deploySibling: "repo-infra-b",
		},
		{
			name: "ansible", factKind: "ansible", keyAttr: "correlation_key", evidenceKey: "role",
			expectKind: "edge", keyPrimary: "repo-a:nginx", keySibling: "repo-b:postgres",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-ops-a", deploySibling: "repo-ops-b",
		},
		{
			name: "cloudformation", factKind: "cloudformation", keyAttr: "correlation_key", evidenceKey: "stack",
			expectKind: "edge", keyPrimary: "repo-a:edge-stack", keySibling: "repo-b:worker-stack",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "terraform_config_state_drift", factKind: "terraform_drift_address", keyAttr: "resource_address",
			expectKind: "finding", keyPrimary: "aws_s3_bucket.logs", keySibling: "aws_s3_bucket.audit",
			driftOrFindAttr: "drift_kind", driftOrFindVal: "added_in_state",
		},
		{
			name: "aws_cloud_runtime_drift", factKind: "aws_cloud_resource_arn", keyAttr: "arn",
			expectKind:      "finding",
			keyPrimary:      "arn:aws:ec2:us-east-1:123456789012:instance/i-primary",
			keySibling:      "arn:aws:ec2:us-east-1:123456789012:instance/i-sibling",
			driftOrFindAttr: "finding_kind", driftOrFindVal: "orphaned_cloud_resource",
		},
		{
			name: "multi_cloud_runtime_drift", factKind: "cloud_resource_uid", keyAttr: "cloud_resource_uid",
			expectKind:      "finding",
			keyPrimary:      "cloud:gcp:proj-1:us-central1:gce_instance:inst-primary",
			keySibling:      "cloud:gcp:proj-1:us-central1:gce_instance:inst-sibling",
			driftOrFindAttr: "finding_kind", driftOrFindVal: "orphaned_cloud_resource",
		},
	}
}

func TestEmbeddedFirstPartyRulePacksPassCorrelationDSLConformance(t *testing.T) {
	t.Parallel()

	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatalf("bundledCorrelationDSLDir() error = %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(root, "..", "..", "..", "..", "..", ".."))
	packsDir := filepath.Join(repoRoot, "go", "internal", "correlation", "rules", "packs")

	entries, err := os.ReadDir(packsDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", packsDir, err)
	}
	var diskNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		diskNames = append(diskNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(diskNames)

	specs := firstPartyConformanceSpecs()
	if len(diskNames) != len(specs) {
		t.Fatalf("embedded YAML pack count = %d (%v), want %d", len(diskNames), diskNames, len(specs))
	}
	firstParty := rules.FirstPartyRulePacks()
	if len(firstParty) != len(specs) {
		t.Fatalf("rules.FirstPartyRulePacks() count = %d, want %d", len(firstParty), len(specs))
	}

	for _, spec := range specs {
		spec := spec
		t.Run(spec.name, func(t *testing.T) {
			t.Parallel()

			packPath := filepath.Join(packsDir, spec.name+".yaml")
			raw, err := os.ReadFile(packPath)
			if err != nil {
				t.Fatalf("ReadFile(%s) error = %v", packPath, err)
			}
			decoded, err := pack.Decode(raw)
			if err != nil {
				t.Fatalf("pack.Decode(%s) error = %v", spec.name, err)
			}
			for _, out := range decoded.Outputs {
				switch out.Kind {
				case pack.OutputEdge:
					if !edgetype.IsRegistered(out.Label) {
						t.Fatalf("pack %s edge output %q uses unregistered edge type %q", spec.name, out.Name, out.Label)
					}
				case pack.OutputNode, pack.OutputNodeProperties:
					if out.Label != "" && !graph.IsRegisteredLabel(out.Label) {
						t.Fatalf("pack %s node output %q uses unregistered label %q", spec.name, out.Name, out.Label)
					}
				}
			}

			fixPath := filepath.Join(t.TempDir(), spec.name+".fixtures.yaml")
			fixBytes, err := buildFirstPartyFixturesYAML(packPath, spec)
			if err != nil {
				t.Fatalf("buildFirstPartyFixturesYAML(%s) error = %v", spec.name, err)
			}
			if err := os.WriteFile(fixPath, fixBytes, 0o600); err != nil {
				t.Fatalf("WriteFile(%s) error = %v", fixPath, err)
			}

			report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
				PackPath:     packPath,
				FixturesPath: fixPath,
			})
			if err != nil {
				t.Fatalf("RunCorrelationDSL(%s) error = %v (checks: %+v)", spec.name, err, report.Checks)
			}
			if !report.Passed() || len(report.Checks) != 6 {
				t.Fatalf("RunCorrelationDSL(%s) report = %+v, want 6/6 passed", spec.name, report)
			}
		})
	}
}

func buildFirstPartyFixturesYAML(packPath string, spec firstPartyConformanceSpec) ([]byte, error) {
	makeAttrs := func(key, repoID, deployRepoID string, meetsConf bool, evType string) map[string]any {
		attrs := map[string]any{
			spec.keyAttr:       key,
			"evidence_type":    evType,
			"meets_confidence": meetsConf,
		}
		if spec.evidenceKey != "" {
			attrs["evidence_key"] = spec.evidenceKey
		}
		if repoID != "" {
			attrs["repo_id"] = repoID
		}
		if deployRepoID != "" {
			attrs["deployment_repo_id"] = deployRepoID
		}
		if spec.driftOrFindAttr != "" {
			attrs[spec.driftOrFindAttr] = spec.driftOrFindVal
		}
		for k, v := range spec.extraAttrs {
			attrs[k] = v
		}
		return attrs
	}

	positiveFact := correlationDSLFact{
		ID:         "fact-1",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, true, spec.factKind),
	}
	siblingFact := correlationDSLFact{
		ID:         "fact-2",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keySibling, spec.repoSibling, spec.deploySibling, true, spec.factKind),
	}
	competingFact := correlationDSLFact{
		ID:         "fact-competing",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deploySibling, true, spec.factKind),
	}
	lowConfFact := correlationDSLFact{
		ID:         "fact-low-conf",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, false, spec.factKind),
	}
	wrongTypeFact := correlationDSLFact{
		ID:         "fact-wrong-type",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, true, "wrong_evidence_type"),
	}
	staleFact := positiveFact
	staleFact.ID = "fact-stale"
	staleFact.Stale = true

	tombstoneFact := positiveFact
	tombstoneFact.Tombstone = true

	corpus := correlationDSLCorpus{
		SchemaVersion: 1,
		ValidPacks:    []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                spec.name + "-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{positiveFact},
			ExpectIntentKinds: []string{spec.expectKind, "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{
			{
				ID:          spec.name + "-negative-low-confidence",
				Pack:        packPath,
				Facts:       []correlationDSLFact{lowConfFact},
				ExpectState: "rejected",
			},
			{
				ID:          spec.name + "-negative-wrong-evidence-type",
				Pack:        packPath,
				Facts:       []correlationDSLFact{wrongTypeFact},
				ExpectState: "rejected",
			},
			{
				ID:          spec.name + "-negative-stale",
				Pack:        packPath,
				Facts:       []correlationDSLFact{staleFact},
				ExpectState: "stale",
			},
		},
		Ambiguous: []correlationDSLCase{{
			ID:           spec.name + "-ambiguous-tied-subject",
			Pack:         packPath,
			Facts:        []correlationDSLFact{positiveFact, competingFact},
			ExpectReason: "tied_confidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    spec.name + "-retraction-sibling",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{positiveFact, siblingFact},
			RemainingFacts:        []correlationDSLFact{tombstoneFact, siblingFact},
			RetractLeftID:         positiveFact.ID,
			SiblingLeftID:         siblingFact.ID,
			ExpectedRetractedKeys: []string{stableIDForTest(spec.name, positiveFact.ID, spec.keyPrimary)},
		}},
	}
	raw, err := yaml.Marshal(corpus)
	if err != nil {
		return nil, fmt.Errorf("marshal corpus: %w", err)
	}
	return raw, nil
}

func stableIDForTest(namespace string, parts ...string) string {
	h := sha256.New()
	h.Write([]byte(namespace))
	for _, p := range parts {
		h.Write([]byte("\x1f" + strconv.Itoa(len(p)) + ":"))
		h.Write([]byte(p))
	}
	return namespace + ":" + hex.EncodeToString(h.Sum(nil))[:32]
}
