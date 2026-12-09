// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package environment

// NamespaceLabelKeys is the documented set of Kubernetes namespace label keys
// checked, in order, for an alias-recognized environment declaration (issue
// #5434): a plain "environment" key plus the Kubernetes-recommended
// "app.kubernetes.io/environment" common label
// (https://kubernetes.io/docs/concepts/overview/working-with-objects/common-labels/).
// docs/public/reference/environment-alias-contract.md names no single key, so
// both are checked.
var NamespaceLabelKeys = []string{
	"environment",
	"app.kubernetes.io/environment",
}

// FromNamespaceLabels decides, for one namespace's label set, whether an
// alias-recognized environment label is present. The first key in
// NamespaceLabelKeys whose value normalizes to a known token wins, and its
// canonical name is returned with true. Canonical never rejects an unknown
// value, so the IsKnownToken check is what keeps an invented environment out:
// an absent or unrecognized value at every key returns ("", false).
func FromNamespaceLabels(labels map[string]string) (canonical string, bound bool) {
	for _, key := range NamespaceLabelKeys {
		raw, present := labels[key]
		if !present {
			continue
		}
		normalized := Normalize(raw)
		if !IsKnownToken(normalized) {
			continue
		}
		return Canonical(normalized), true
	}
	return "", false
}
