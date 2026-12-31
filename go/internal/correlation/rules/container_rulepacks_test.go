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

func TestContainerRulePacksShipFirstPartyCoverageForSupportedFamilies(t *testing.T) {
	t.Parallel()

	packs := []RulePack{
		DockerfileRulePack(),
		DockerComposeRulePack(),
		GitHubActionsRulePack(),
		JenkinsRulePack(),
		HelmRulePack(),
		ArgoCDRulePack(),
		KustomizeRulePack(),
		TerraformConfigRulePack(),
		CloudFormationRulePack(),
	}

	for _, pack := range packs {
		pack := pack
		t.Run(pack.Name, func(t *testing.T) {
			t.Parallel()

			if err := pack.Validate(); err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
			if !containsRuleKind(pack.Rules, RuleKindExtractKey) {
				t.Fatalf("pack %q missing extract_key rule", pack.Name)
			}
			if !containsRuleKind(pack.Rules, RuleKindMatch) {
				t.Fatalf("pack %q missing match rule", pack.Name)
			}
			if !containsRuleKind(pack.Rules, RuleKindAdmit) {
				t.Fatalf("pack %q missing admit rule", pack.Name)
			}
			if !containsRuleKind(pack.Rules, RuleKindExplain) {
				t.Fatalf("pack %q missing explain rule", pack.Name)
			}
			if pack.MinAdmissionConfidence < 0.75 {
				t.Fatalf("pack %q MinAdmissionConfidence = %v, want >= 0.75", pack.Name, pack.MinAdmissionConfidence)
			}
			if len(pack.RequiredEvidence) == 0 {
				t.Fatalf("pack %q missing required evidence constraints", pack.Name)
			}
		})
	}
}

func TestContainerRulePacksReturnsStableOrder(t *testing.T) {
	t.Parallel()

	got := ContainerRulePacks()
	want := []string{
		"dockerfile",
		"docker_compose",
		"github_actions",
		"jenkins",
		"helm",
		"argocd",
		"kustomize",
		"terraform_config",
		"cloudformation",
	}
	if len(got) != len(want) {
		t.Fatalf("len(ContainerRulePacks()) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i] {
			t.Fatalf("ContainerRulePacks()[%d].Name = %q, want %q", i, got[i].Name, want[i])
		}
	}
}

func TestFirstPartyRulePacksShipCoverageForSupportedFamilies(t *testing.T) {
	t.Parallel()

	got := FirstPartyRulePacks()
	want := []string{
		"dockerfile",
		"docker_compose",
		"github_actions",
		"jenkins",
		"helm",
		"argocd",
		"kustomize",
		"terraform_config",
		"terragrunt",
		"ansible",
		"cloudformation",
		"terraform_config_state_drift",
		"aws_cloud_runtime_drift",
		"multi_cloud_runtime_drift",
	}
	if len(got) != len(want) {
		t.Fatalf("len(FirstPartyRulePacks()) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i] {
			t.Fatalf("FirstPartyRulePacks()[%d].Name = %q, want %q", i, got[i].Name, want[i])
		}
	}
}

func TestEmbeddedYAMLRulePacksDecodeStrictlyAndMatchFirstPartyPacks(t *testing.T) {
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

	firstParty := FirstPartyRulePacks()
	if len(yamlNames) != len(firstParty) {
		t.Fatalf("embedded YAML count = %d (%v), want %d", len(yamlNames), yamlNames, len(firstParty))
	}
	for _, rp := range firstParty {
		rp := rp
		t.Run(rp.Name, func(t *testing.T) {
			t.Parallel()

			if rp.Declarative == nil {
				t.Fatalf("pack %q Declarative = nil, want decoded correlation-pack/v1 pack", rp.Name)
			}
			loaded, err := LoadPack(rp.Name)
			if err != nil {
				t.Fatalf("LoadPack(%q) error = %v", rp.Name, err)
			}
			if loaded.TiePolicy != pack.TieAbstainAmbiguous {
				t.Fatalf("pack %q tie_policy = %q, want %q", rp.Name, loaded.TiePolicy, pack.TieAbstainAmbiguous)
			}
			if loaded.TruthCeiling != pack.CoreTruthCeiling {
				t.Fatalf("pack %q truth_ceiling = %q, want %q", rp.Name, loaded.TruthCeiling, pack.CoreTruthCeiling)
			}
			for _, out := range loaded.Outputs {
				switch out.Kind {
				case pack.OutputEdge:
					if !edgetype.IsRegistered(out.Label) {
						t.Fatalf("pack %q edge output %q uses unregistered edge type %q", rp.Name, out.Name, out.Label)
					}
				case pack.OutputNode, pack.OutputNodeProperties:
					if out.Label != "" && !graph.IsRegisteredLabel(out.Label) {
						t.Fatalf("pack %q node output %q uses unregistered label %q", rp.Name, out.Name, out.Label)
					}
				}
			}
		})
	}
}

func containsRuleKind(rules []Rule, want RuleKind) bool {
	for _, rule := range rules {
		if rule.Kind == want {
			return true
		}
	}
	return false
}
