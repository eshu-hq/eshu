// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package version implements ecosystem-specific version comparators, range
// evaluators, PURL and CPE 2.3 matchers, OS release-line selectors, and
// remediation recommendation builders for supply-chain impact evaluation.
//
// Every comparator fails closed on malformed or cross-line version syntax:
// unparseable advisories or unverified OS distribution release lines degrade to
// possibly_affected with explicit match reasons rather than claiming exact
// impact or known-fixed safety.
package version
