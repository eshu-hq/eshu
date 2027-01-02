// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import "github.com/eshu-hq/eshu/go/internal/correlation/pack"

// DockerfileRulePack returns the first-party correlation pack for Dockerfiles.
func DockerfileRulePack() pack.Pack { return mustLoadPack("dockerfile") }

// DockerComposeRulePack returns the first-party correlation pack for Docker
// Compose services.
func DockerComposeRulePack() pack.Pack { return mustLoadPack("docker_compose") }

// GitHubActionsRulePack returns the first-party correlation pack for GitHub Actions.
func GitHubActionsRulePack() pack.Pack { return mustLoadPack("github_actions") }

// JenkinsRulePack returns the first-party correlation pack for Jenkins delivery.
func JenkinsRulePack() pack.Pack { return mustLoadPack("jenkins") }

// HelmRulePack returns the first-party correlation pack for Helm config.
func HelmRulePack() pack.Pack { return mustLoadPack("helm") }

// ArgoCDRulePack returns the first-party correlation pack for ArgoCD config.
func ArgoCDRulePack() pack.Pack { return mustLoadPack("argocd") }

// KustomizeRulePack returns the first-party correlation pack for Kustomize
// deployment config.
func KustomizeRulePack() pack.Pack { return mustLoadPack("kustomize") }

// TerraformConfigRulePack returns the first-party correlation pack for Terraform config.
func TerraformConfigRulePack() pack.Pack { return mustLoadPack("terraform_config") }

// TerragruntRulePack returns the first-party correlation pack for Terragrunt
// config discovery.
func TerragruntRulePack() pack.Pack { return mustLoadPack("terragrunt") }

// AnsibleRulePack returns the first-party correlation pack for Ansible role
// discovery.
func AnsibleRulePack() pack.Pack { return mustLoadPack("ansible") }

// CloudFormationRulePack returns the first-party correlation pack for
// CloudFormation template evidence.
func CloudFormationRulePack() pack.Pack { return mustLoadPack("cloudformation") }
