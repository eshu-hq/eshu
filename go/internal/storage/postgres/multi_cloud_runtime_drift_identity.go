// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"strings"
)

var (
	gcpWWWGoogleAPIsSelfLinkPattern = regexp.MustCompile(`^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$`)
	gcpSvcGoogleAPIsSelfLinkPattern = regexp.MustCompile(`^https://([a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$`)
)

// normalizeTerraformGCPIdentity rewrites real Terraform google-provider
// self_link URLs to Cloud Asset Inventory full_resource_name format
// (//<service>.googleapis.com/<rest>), while leaving CAI //..., Azure
// /subscriptions/..., AWS ARNs, and non-googleapis URLs unchanged.
func normalizeTerraformGCPIdentity(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return trimmed
	}
	if match := gcpWWWGoogleAPIsSelfLinkPattern.FindStringSubmatch(trimmed); len(match) == 3 {
		return "//" + match[1] + ".googleapis.com/" + match[2]
	}
	if match := gcpSvcGoogleAPIsSelfLinkPattern.FindStringSubmatch(trimmed); len(match) == 3 && match[1] != "www" {
		return "//" + match[1] + ".googleapis.com/" + match[2]
	}
	return trimmed
}

// azureStateIdentityPrefix roots every Azure ARM resource id. The shared
// cloud_resource_uid keyspace treats Azure ids as case-insensitive (it lower-cases
// them before hashing), so the state-to-observed join must fold only identities
// of this shape and never AWS ARNs or GCP full resource names.
const azureStateIdentityPrefix = "/subscriptions/"

// azureStateFoldKey returns the case-folded match key for an Azure ARM resource
// id and reports whether the identity is Azure-shaped. Azure ARM ids are
// case-insensitive per Azure, so the key is the lower-cased identity. AWS ARNs and
// GCP full resource names are case-significant and are never folded, so a
// non-Azure identity reports false and keeps its exact-match semantics.
func azureStateFoldKey(identity string) (string, bool) {
	lowered := strings.ToLower(strings.TrimSpace(identity))
	if !strings.HasPrefix(lowered, azureStateIdentityPrefix) {
		return "", false
	}
	return lowered, true
}

// uidForMatchedStateIdentity resolves a Terraform-state native identity to the
// observed cloud_resource_uid it joins. It tries an exact, case-significant match
// first so AWS ARNs and GCP full resource names that differ only in casing never
// collapse onto a distinct observed identity, then falls back to an Azure-only
// case-folded match so an ARM id that differs only in casing from the observed
// arm_resource_id still joins. A miss returns false and the row is dropped rather
// than guessed onto the wrong uid.
func uidForMatchedStateIdentity(uidByIdentity, uidByAzureFold map[string]string, matched string) (string, bool) {
	matched = strings.TrimSpace(matched)
	if uid, ok := uidByIdentity[matched]; ok {
		return uid, true
	}
	if normalized := normalizeTerraformGCPIdentity(matched); normalized != matched {
		if uid, ok := uidByIdentity[normalized]; ok {
			return uid, true
		}
	}
	if key, ok := azureStateFoldKey(matched); ok {
		if uid, ok := uidByAzureFold[key]; ok {
			return uid, true
		}
	}
	return "", false
}
