// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"strings"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"
)

// topologyLabelValueAliased resolves one logical label key from exact
// claims first: direct label-map entries under any alias name plus declared
// extra fields (service_ref, app name, typed OTEL fields). Exact aliases
// that disagree are a conflict, not a precedence order. Referenced and
// discovered label sets enumerate values seen in a backend or query, so
// they are fallback evidence only when no exact claim exists; in that role
// they must still agree on exactly one distinct value.
func topologyLabelValueAliased(direct map[string]string, extras []string, sets []observabilityv1.LabelValueSet, names ...string) string {
	exact := map[string]struct{}{}
	claim := func(value string) {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			exact[trimmed] = struct{}{}
		}
	}
	for _, name := range names {
		claim(direct[name])
	}
	for _, extra := range extras {
		claim(extra)
	}
	if len(exact) > 1 {
		return ""
	}
	if len(exact) == 1 {
		for value := range exact {
			return value
		}
	}
	return singleLabelValue(sets, names...)
}

// singleLabelValue returns the one distinct value of a label across the
// sets and across every alias name, or "" when the label is absent or the
// aliases together carry more than one distinct value (ambiguous — the
// caller must not bridge on it). Aliases are alternate spellings of one
// key, so service=checkout with app=billing is a conflict, not a fallback.
func singleLabelValue(sets []observabilityv1.LabelValueSet, names ...string) string {
	distinct := map[string]struct{}{}
	for _, set := range sets {
		matched := false
		for _, want := range names {
			if strings.EqualFold(strings.TrimSpace(set.Name), want) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, value := range set.Values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				distinct[trimmed] = struct{}{}
			}
		}
	}
	if len(distinct) != 1 {
		return ""
	}
	for value := range distinct {
		return value
	}
	return ""
}
