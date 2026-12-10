// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"strings"
	"unicode"
)

// Closed AccountMetadataRow.Environment classification values.
const (
	AccountEnvProd    = "PROD"
	AccountEnvNonProd = "NON-PROD"
	AccountEnvUnknown = "UNKNOWN"
)

// envTagKeys lists lowercased AWS Organizations account tag keys treated as
// authoritative environment declarations.
var envTagKeys = map[string]struct{}{
	"env":             {},
	"environment":     {},
	"aws:environment": {},
	"stage":           {},
	"tier":            {},
}

// nonProdCompoundMarkers are checked on normalized text before token matching
// so hyphenated or glued negations such as "non-prod" or "preprod" always take
// precedence over any "prod" substring.
var nonProdCompoundMarkers = []string{
	"non-prod",
	"non_prod",
	"nonprod",
	"not-prod",
	"not_prod",
	"notprod",
	"pre-prod",
	"pre_prod",
	"preprod",
	"nonprd",
	"preprd",
	"notprd",
	"nonlive",
	"prelive",
	"notlive",
	"lower-env",
	"lower_env",
	"lower env",
}

var negationPrefixTokens = map[string]struct{}{
	"non": {},
	"not": {},
	"pre": {},
}

var nonProdTokens = map[string]struct{}{
	"dev":          {},
	"development":  {},
	"qa":           {},
	"stage":        {},
	"staging":      {},
	"stg":          {},
	"sandbox":      {},
	"sbx":          {},
	"nonprod":      {},
	"preprod":      {},
	"test":         {},
	"testing":      {},
	"uat":          {},
	"sit":          {},
	"perf":         {},
	"demo":         {},
	"lab":          {},
	"playground":   {},
	"experimental": {},
	"np":           {},
}

var prodTokens = map[string]struct{}{
	"prod":       {},
	"production": {},
	"prd":        {},
	"live":       {},
}

// ClassifyAccountEnvironment deterministically classifies a cloud account into
// AccountEnvProd ("PROD"), AccountEnvNonProd ("NON-PROD"), or
// AccountEnvUnknown ("UNKNOWN") from explicit environment tags, organizational
// unit path, and account alias/name.
//
// Precedence rules:
//  1. Explicit environment tags (env, environment, aws:environment, stage, tier)
//     are evaluated first; if multiple tags disagree, NON-PROD wins fail-safe.
//  2. Otherwise orgUnitPath and alias are evaluated together; any NON-PROD
//     signal in either overrides any PROD signal (e.g. "non-prod", "pre-prod",
//     "staging-prod-mirror", or an account under /Root/Non-Prod/).
//  3. Token matching ignores unrelated substrings such as "product" or
//     "reproduce" so they do not false-positive as PROD.
func ClassifyAccountEnvironment(alias, orgUnitPath string, tags map[string]string) string {
	if len(tags) > 0 {
		tagSawProd := false
		for key, value := range tags {
			if _, ok := envTagKeys[strings.ToLower(strings.TrimSpace(key))]; !ok {
				continue
			}
			switch classifyTextEnvironment(value) {
			case AccountEnvNonProd:
				return AccountEnvNonProd
			case AccountEnvProd:
				tagSawProd = true
			}
		}
		if tagSawProd {
			return AccountEnvProd
		}
	}

	sawProd := false
	for _, signal := range []string{orgUnitPath, alias} {
		switch classifyTextEnvironment(signal) {
		case AccountEnvNonProd:
			return AccountEnvNonProd
		case AccountEnvProd:
			sawProd = true
		}
	}
	if sawProd {
		return AccountEnvProd
	}
	return AccountEnvUnknown
}

func classifyTextEnvironment(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return AccountEnvUnknown
	}
	for _, marker := range nonProdCompoundMarkers {
		if strings.Contains(lower, marker) {
			return AccountEnvNonProd
		}
	}

	tokens := splitAlnumTokens(lower)
	sawProd := false
	prevBase := ""
	for _, tok := range tokens {
		base := trimTrailingDigits(tok)
		if base == "" {
			prevBase = ""
			continue
		}
		if _, ok := nonProdTokens[base]; ok {
			return AccountEnvNonProd
		}
		if _, ok := prodTokens[base]; ok {
			if _, negated := negationPrefixTokens[prevBase]; negated {
				return AccountEnvNonProd
			}
			sawProd = true
		}
		prevBase = base
	}
	if sawProd {
		return AccountEnvProd
	}
	return AccountEnvUnknown
}

func splitAlnumTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func trimTrailingDigits(s string) string {
	end := len(s)
	for end > 0 && s[end-1] >= '0' && s[end-1] <= '9' {
		end--
	}
	return s[:end]
}
