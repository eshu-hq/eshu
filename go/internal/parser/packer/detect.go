// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"path/filepath"
	"strings"
)

var knownPackerBuilderTypes = map[string]struct{}{
	"amazon-ebs":          {},
	"amazon-instance":     {},
	"amazon-chroot":       {},
	"amazon-ebssurrogate": {},
	"amazon-ebsvolume":    {},
	"googlecompute":       {},
	"azure-arm":           {},
	"azure-chroot":        {},
	"docker":              {},
	"qemu":                {},
	"virtualbox-iso":      {},
	"virtualbox-ovf":      {},
	"vmware-iso":          {},
	"vmware-vmx":          {},
	"vsphere-iso":         {},
	"vsphere-clone":       {},
	"digitalocean":        {},
	"null":                {},
}

var knownPackerProvisionerTypes = map[string]struct{}{
	"shell":             {},
	"shell-local":       {},
	"ansible":           {},
	"ansible-local":     {},
	"file":              {},
	"breakpoint":        {},
	"chef-client":       {},
	"chef-solo":         {},
	"puppet-masterless": {},
	"puppet-server":     {},
	"salt-masterless":   {},
	"powershell":        {},
	"windows-shell":     {},
	"windows-restart":   {},
	"windows-update":    {},
	"inspec":            {},
	"sleep":             {},
}

var knownPackerPostProcessorTypes = map[string]struct{}{
	"manifest":             {},
	"shell-local":          {},
	"checksum":             {},
	"compress":             {},
	"artifice":             {},
	"docker-import":        {},
	"docker-push":          {},
	"docker-save":          {},
	"docker-tag":           {},
	"vagrant":              {},
	"vagrant-cloud":        {},
	"vsphere":              {},
	"vsphere-template":     {},
	"amazon-import":        {},
	"googlecompute-import": {},
	"googlecompute-export": {},
	"azure-dtl":            {},
}

// IsHCLPath reports whether path is a Packer HCL2 configuration or variable file.
func IsHCLPath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	return strings.HasSuffix(lower, ".pkr.hcl") || strings.HasSuffix(lower, ".pkrvars.hcl")
}

// IsRuntimeJSONPath reports whether path is a Packer JSON template path
// eligible for IaC runtime evidence without colliding with package manifests,
// lockfiles, TypeScript configs, or Terraform variable JSON files.
func IsRuntimeJSONPath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	base := filepath.Base(slashed)
	if strings.HasSuffix(base, ".pkr.json") {
		return true
	}
	if !strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".tfvars.json") {
		return false
	}
	if !strings.HasPrefix(slashed, "packer/") && !strings.Contains(slashed, "/packer/") {
		return false
	}
	return !isExcludedJSONFilename(base)
}

// IsJSONDocument reports whether a decoded JSON object represents a Packer
// template without colliding with package manifests, lockfiles, TypeScript
// configs, or CloudFormation templates.
func IsJSONDocument(path string, document map[string]any) bool {
	if len(document) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(path))
	if isExcludedJSONFilename(base) {
		return false
	}
	if isCloudFormationObject(document) {
		return false
	}
	if strings.HasSuffix(base, ".pkr.json") {
		return true
	}
	builders, ok := document["builders"].([]any)
	if !ok || len(builders) == 0 {
		return false
	}
	for _, raw := range builders {
		builder, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		builderType, _ := builder["type"].(string)
		if _, known := knownPackerBuilderTypes[strings.ToLower(strings.TrimSpace(builderType))]; known {
			return true
		}
	}
	if provs, ok := document["provisioners"].([]any); ok && hasKnownPackerProvisionerType(provs) {
		return true
	}
	if pps, ok := document["post-processors"].([]any); ok && hasKnownPackerPostProcessorType(pps) {
		return true
	}
	return false
}

func hasKnownPackerProvisionerType(provs []any) bool {
	for _, raw := range provs {
		prov, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		provType, _ := prov["type"].(string)
		if _, known := knownPackerProvisionerTypes[strings.ToLower(strings.TrimSpace(provType))]; known {
			return true
		}
	}
	return false
}

func hasKnownPackerPostProcessorType(items []any) bool {
	for _, raw := range items {
		switch typed := raw.(type) {
		case string:
			if _, known := knownPackerPostProcessorTypes[strings.ToLower(strings.TrimSpace(typed))]; known {
				return true
			}
		case map[string]any:
			ppType, _ := typed["type"].(string)
			if _, known := knownPackerPostProcessorTypes[strings.ToLower(strings.TrimSpace(ppType))]; known {
				return true
			}
		case []any:
			if hasKnownPackerPostProcessorType(typed) {
				return true
			}
		}
	}
	return false
}

func isExcludedJSONFilename(base string) bool {
	switch base {
	case "package.json", "package-lock.json", "composer.json", "composer.lock",
		"packages.lock.json", "pipfile.lock", "package.resolved", "global.json", ".fvmrc":
		return true
	}
	return strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json")
}

func isCloudFormationObject(document map[string]any) bool {
	if _, ok := document["AWSTemplateFormatVersion"]; ok {
		return true
	}
	if _, hasRes := document["Resources"]; hasRes {
		if _, hasOut := document["Outputs"]; hasOut {
			return true
		}
		if _, hasParam := document["Parameters"]; hasParam {
			return true
		}
	}
	return false
}
