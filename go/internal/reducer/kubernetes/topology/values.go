// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"sort"
	"strings"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

func singleParentNamespace(routeNamespace string, parents []kuberneteslivev1.GatewayParentRef) string {
	namespace := ""
	for _, parent := range parents {
		ns := deref(parent.Namespace)
		if ns == "" {
			ns = routeNamespace
		}
		if namespace != "" && namespace != ns {
			return ""
		}
		namespace = ns
	}
	return namespace
}

// instanceIDFromProviderID returns the EC2 instance id from an AWS
// providerID (aws:///<zone>/<instance-id>), or "" for any other shape.
func instanceIDFromProviderID(providerID string) string {
	if !strings.HasPrefix(providerID, "aws://") {
		return ""
	}
	last := providerID[strings.LastIndex(providerID, "/")+1:]
	if !strings.HasPrefix(last, "i-") || len(last) < 3 {
		return ""
	}
	return last
}

func flattenSelector(selector map[string]string) []string {
	out := make([]string, 0, len(selector))
	for key, value := range selector {
		out = append(out, key+"="+value)
	}
	sort.Strings(out)
	return out
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

// optional returns the trimmed value, or nil so the writer clears it.
func optional(v *string) any { return optionalString(deref(v)) }

func optionalString(v string) any {
	if v = strings.TrimSpace(v); v == "" {
		return nil
	}
	return v
}

func sortedUnique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
