// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

// ContainerRulePacks returns the first-party rule packs for the initial
// container correlation slice.
func ContainerRulePacks() []RulePack {
	return []RulePack{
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
}

// FirstPartyRulePacks returns the shipped rule packs for every currently
// supported evidence family in the correlation layer.
func FirstPartyRulePacks() []RulePack {
	return []RulePack{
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
}

// DockerfileRulePack returns the first-party correlation rules for Dockerfiles.
func DockerfileRulePack() RulePack { return mustLoadRulePack("dockerfile") }

// DockerComposeRulePack returns the first-party correlation rules for Docker
// Compose services.
func DockerComposeRulePack() RulePack { return mustLoadRulePack("docker_compose") }

// GitHubActionsRulePack returns the first-party correlation rules for GitHub Actions.
func GitHubActionsRulePack() RulePack { return mustLoadRulePack("github_actions") }

// JenkinsRulePack returns the first-party correlation rules for Jenkins delivery.
func JenkinsRulePack() RulePack { return mustLoadRulePack("jenkins") }

// HelmRulePack returns the first-party correlation rules for Helm config.
func HelmRulePack() RulePack { return mustLoadRulePack("helm") }

// ArgoCDRulePack returns the first-party correlation rules for ArgoCD config.
func ArgoCDRulePack() RulePack { return mustLoadRulePack("argocd") }

// KustomizeRulePack returns the first-party correlation rules for Kustomize
// deployment config.
func KustomizeRulePack() RulePack { return mustLoadRulePack("kustomize") }

// TerraformConfigRulePack returns the first-party correlation rules for Terraform config.
func TerraformConfigRulePack() RulePack { return mustLoadRulePack("terraform_config") }

// TerragruntRulePack returns the first-party correlation rules for Terragrunt
// config discovery.
func TerragruntRulePack() RulePack { return mustLoadRulePack("terragrunt") }

// AnsibleRulePack returns the first-party correlation rules for Ansible role
// discovery.
func AnsibleRulePack() RulePack { return mustLoadRulePack("ansible") }

// CloudFormationRulePack returns the first-party correlation rules for
// CloudFormation template evidence.
func CloudFormationRulePack() RulePack { return mustLoadRulePack("cloudformation") }
