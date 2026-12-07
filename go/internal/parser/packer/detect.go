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

// IsHCLPath reports whether path is a Packer HCL2 configuration or variable file.
func IsHCLPath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	return strings.HasSuffix(lower, ".pkr.hcl") || strings.HasSuffix(lower, ".pkrvars.hcl")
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
	if provs, ok := document["provisioners"].([]any); ok && len(provs) > 0 {
		return true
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
