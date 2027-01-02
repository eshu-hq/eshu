// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

func TestShippedFirstPartyPacksCoverSupportedFamilies(t *testing.T) {
	t.Parallel()

	packs := []pack.Pack{
		DockerfileRulePack(),
		DockerComposeRulePack(),
		GitHubActionsRulePack(),
		JenkinsRulePack(),
		HelmRulePack(),
		ArgoCDRulePack(),
		KustomizeRulePack(),
		TerraformConfigRulePack(),
		TerragruntRulePack(),
		AnsibleRulePack(),
		CloudFormationRulePack(),
		TerraformConfigStateDriftRulePack(),
		AWSCloudRuntimeDriftRulePack(),
		MultiCloudRuntimeDriftRulePack(),
	}

	for _, p := range packs {
		p := p
		t.Run(p.Metadata.Name, func(t *testing.T) {
			t.Parallel()

			if err := p.Validate(); err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
			for _, kind := range []pack.RuleKind{
				pack.RuleKindExtractKey,
				pack.RuleKindMatch,
				pack.RuleKindAdmit,
				pack.RuleKindExplain,
			} {
				if !containsRuleKind(p.Rules, kind) {
					t.Fatalf("pack %q missing %q rule", p.Metadata.Name, kind)
				}
			}
			for _, r := range p.Rules {
				if r.Kind == pack.RuleKindAdmit && (r.MinConfidence == nil || *r.MinConfidence < 0.75) {
					t.Fatalf("pack %q admit rule %q MinConfidence = %v, want >= 0.75", p.Metadata.Name, r.Name, r.MinConfidence)
				}
			}
		})
	}
}

func TestEmbeddedYAMLRulePacksDecodeStrictlyAndMatchShippedLoaders(t *testing.T) {
	t.Parallel()

	entries, err := fs.ReadDir(EmbeddedPacks, "packs")
	if err != nil {
		t.Fatalf("fs.ReadDir(EmbeddedPacks, packs) error = %v", err)
	}
	var yamlNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		yamlNames = append(yamlNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(yamlNames)

	shipped := []pack.Pack{
		DockerfileRulePack(),
		DockerComposeRulePack(),
		GitHubActionsRulePack(),
		JenkinsRulePack(),
		HelmRulePack(),
		ArgoCDRulePack(),
		KustomizeRulePack(),
		TerraformConfigRulePack(),
		TerragruntRulePack(),
		AnsibleRulePack(),
		CloudFormationRulePack(),
		TerraformConfigStateDriftRulePack(),
		AWSCloudRuntimeDriftRulePack(),
		MultiCloudRuntimeDriftRulePack(),
	}
	if len(yamlNames) != len(shipped) {
		t.Fatalf("embedded YAML count = %d (%v), want %d", len(yamlNames), yamlNames, len(shipped))
	}
	for _, p := range shipped {
		p := p
		t.Run(p.Metadata.Name, func(t *testing.T) {
			t.Parallel()

			loaded, err := LoadPack(p.Metadata.Name)
			if err != nil {
				t.Fatalf("LoadPack(%q) error = %v", p.Metadata.Name, err)
			}
			if loaded.TiePolicy != pack.TieAbstainAmbiguous {
				t.Fatalf("pack %q tie_policy = %q, want %q", p.Metadata.Name, loaded.TiePolicy, pack.TieAbstainAmbiguous)
			}
			if loaded.TruthCeiling != pack.CoreTruthCeiling {
				t.Fatalf("pack %q truth_ceiling = %q, want %q", p.Metadata.Name, loaded.TruthCeiling, pack.CoreTruthCeiling)
			}
			for _, out := range loaded.Outputs {
				switch out.Kind {
				case pack.OutputEdge:
					if !edgetype.IsRegistered(out.Label) {
						t.Fatalf("pack %q edge output %q uses unregistered edge type %q", p.Metadata.Name, out.Name, out.Label)
					}
				case pack.OutputNode, pack.OutputNodeProperties:
					if out.Label != "" && !graph.IsRegisteredLabel(out.Label) {
						t.Fatalf("pack %q node output %q uses unregistered label %q", p.Metadata.Name, out.Name, out.Label)
					}
				}
			}
		})
	}
}

func TestLoadPackRejectsInvalidNames(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"", " ", "../secret", "a/b", "dockerfile.yaml", "nonexistent_pack"} {
		if _, err := LoadPack(name); err == nil {
			t.Errorf("LoadPack(%q) error = nil, want error", name)
		}
	}
}

func containsRuleKind(rules []pack.Rule, want pack.RuleKind) bool {
	for _, rule := range rules {
		if rule.Kind == want {
			return true
		}
	}
	return false
}
