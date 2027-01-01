// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"net/url"
	"strings"
)

// Argo CD destination and generator types consumed by structured evidence
// emission in argocd_evidence.go and structured_family_evidence.go.

type argocdDiscoveryTarget struct {
	repoURL string
	path    string
}

type argocdTemplateSourceSpec struct {
	repoURL string
	path    string
	chart   string
}

type argocdDestination struct {
	name      string
	namespace string
	server    string
}

func argocdDestinationPlatformID(destination argocdDestination) string {
	if isArgoTemplateString(destination.name) || isArgoTemplateString(destination.server) {
		return ""
	}
	clusterName := normalizePlatformToken(destination.name)
	if clusterName != "" {
		return "platform:kubernetes:none:cluster/" + clusterName + ":none:none"
	}
	host := normalizePlatformToken(argocdDestinationHost(destination.server))
	if host == "" {
		return ""
	}
	return "platform:kubernetes:none:server/" + host + ":none:none"
}

func argocdDestinationHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
}

func normalizePlatformToken(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return ""
	}
	replacer := strings.NewReplacer(" ", "-", "\t", "-", "\n", "-", "\r", "-")
	return replacer.Replace(raw)
}
