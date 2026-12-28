// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"strings"
	"time"
)

// frameworkCatalogDate is the UTC day the curated framework and Java
// vendor-build tables below were last refreshed from endoflife.date (plus
// the JBoss Seam archive note). It plays the SnapshotDate role for
// FrameworkAnswer age math so operators can tell a stale table from a fresh
// one without any network access.
const frameworkCatalogDate = "2026-12-07"

// FrameworkAnswer is the join of one declared framework, servlet-container,
// or Java vendor-build version with the curated EOL catalog.
type FrameworkAnswer struct {
	// Status is one of the Status constants.
	Status string `json:"status"`
	// Framework is the canonical catalog name that resolved.
	Framework string `json:"framework,omitempty"`
	// Cycle is the matched catalog cycle, empty when unknown.
	Cycle string `json:"cycle,omitempty"`
	// EOLDate is the catalog's end-of-life day, empty when the line is
	// rolling or the status is unknown.
	EOLDate string `json:"eol_date,omitempty"`
	// SupportDate is the catalog's end-of-active-support day, empty when
	// the product does not publish one.
	SupportDate string `json:"support_date,omitempty"`
	// Unmaintained marks lines whose upstream archived the project, so the
	// EOL signal rests on the archive rather than a dated release.
	Unmaintained bool `json:"unmaintained,omitempty"`
	// Source names the catalog provenance (endoflife.date product or a
	// curated archive note) so the signal stays explainable.
	Source string `json:"source,omitempty"`
	// CatalogDate is the UTC day of the curated table fetch, YYYY-MM-DD.
	CatalogDate string `json:"catalog_date"`
	// CatalogAgeDays is whole days from the catalog to the query clock,
	// clamped at zero.
	CatalogAgeDays int `json:"catalog_age_days"`
	// Stale is true when the catalog is past its refresh window.
	Stale bool `json:"stale"`
}

// frameworkCatalogEntry is one curated product line: the cycles endoflife.date
// (or the archive note) reports plus the provenance to cite for it.
type frameworkCatalogEntry struct {
	canonical string
	source    string
	cycles    []cycle
	// unmaintained marks archive-ended projects (JBoss Seam): every cataloged
	// cycle is EOL even though no vendor publishes per-cycle EOL days.
	unmaintained bool
}

// frameworkCatalog is keyed by canonical product name. Per-cycle EOL and
// support days come from endoflife.date (fetched frameworkCatalogDate);
// JBoss Seam 2.x comes from the upstream project archive, which ended the
// line with no maintained successor.
var frameworkCatalog = map[string]frameworkCatalogEntry{
	"tomcat": {
		canonical: "tomcat",
		source:    "endoflife.date/tomcat",
		cycles: []cycle{
			{Cycle: "11.0", EOLFalse: true},
			{Cycle: "10.1", EOLFalse: true},
			{Cycle: "10.0", EOL: "2022-10-31"},
			{Cycle: "9.0", EOL: "2027-03-31"},
			{Cycle: "8.5", EOL: "2024-03-31"},
			{Cycle: "8.0", EOL: "2018-06-30"},
			{Cycle: "7", EOL: "2021-03-31"},
			{Cycle: "6", EOL: "2016-12-31"},
		},
	},
	"struts": {
		canonical: "struts",
		source:    "endoflife.date/apache-struts",
		cycles: []cycle{
			{Cycle: "7", EOLFalse: true},
			{Cycle: "6", EOLFalse: true},
			{Cycle: "2.5", EOL: "2024-04-30"},
			{Cycle: "2.3", EOL: "2019-05-14"},
			// Struts 2.x is a dead major line: every release below 2.3 is
			// EOL, so a bare "2" cycle stays EOL rather than unknown.
			{Cycle: "2", EOL: "2019-05-14"},
		},
	},
	"spring-framework": {
		canonical: "spring-framework",
		source:    "endoflife.date/spring-framework",
		cycles: []cycle{
			{Cycle: "7.1", EOL: "2027-12-31"},
			{Cycle: "7.0", EOL: "2027-07-31"},
			{Cycle: "6.2", EOL: "2026-06-30"},
			{Cycle: "6.1", EOL: "2025-06-30"},
			{Cycle: "6.0", EOL: "2024-06-30"},
			{Cycle: "5.3", EOL: "2024-08-31"},
			{Cycle: "5.2", EOL: "2021-12-31"},
		},
	},
	"jboss-seam": {
		canonical:    "jboss-seam",
		source:       "curated: JBoss Seam archived upstream with no maintained successor; last release 2.3.1.Final (2012)",
		unmaintained: true,
		cycles: []cycle{
			{Cycle: "2", EOL: "2012-12-31"},
		},
	},
	"jboss-eap": {
		canonical: "jboss-eap",
		source:    "endoflife.date/redhat-jboss-eap",
		cycles: []cycle{
			{Cycle: "8", EOL: "2031-02-05", Support: "2028-02-05"},
			{Cycle: "7", EOL: "2025-06-30", Support: "2023-12-31"},
			{Cycle: "6", EOL: "2019-06-30", Support: "2016-06-30"},
			{Cycle: "5", EOL: "2016-11-30", Support: "2013-11-30"},
		},
	},
	"laravel": {
		canonical: "laravel",
		source:    "endoflife.date/laravel",
		cycles: []cycle{
			{Cycle: "13", EOL: "2028-03-17", Support: "2027-09-30"},
			{Cycle: "12", EOL: "2027-02-24", Support: "2026-08-13"},
			{Cycle: "11", EOL: "2026-03-12", Support: "2025-09-03"},
			{Cycle: "10", EOL: "2025-02-04", Support: "2024-08-06"},
			{Cycle: "9", EOL: "2024-02-06", Support: "2023-08-08"},
			{Cycle: "8", EOL: "2023-01-24", Support: "2022-07-26"},
			{Cycle: "7", EOL: "2021-03-03", Support: "2020-10-06"},
			{Cycle: "6", EOL: "2022-09-06", Support: "2022-01-25"},
		},
	},
	"symfony": {
		canonical: "symfony",
		source:    "endoflife.date/symfony",
		cycles: []cycle{
			{Cycle: "8.2", EOL: "2027-07-31", Support: "2027-07-31"},
			{Cycle: "8.1", EOL: "2027-01-31", Support: "2027-01-31"},
			{Cycle: "8.0", EOL: "2026-07-31", Support: "2026-07-31"},
			{Cycle: "7.4", EOL: "2029-11-30", Support: "2028-11-30"},
			{Cycle: "7.3", EOL: "2026-01-31", Support: "2026-01-31"},
			{Cycle: "7.2", EOL: "2025-07-31", Support: "2025-07-31"},
			{Cycle: "7.1", EOL: "2025-01-31", Support: "2025-01-31"},
			{Cycle: "7.0", EOL: "2024-07-31", Support: "2024-07-31"},
			{Cycle: "6.4", EOL: "2027-11-30", Support: "2026-11-30"},
			{Cycle: "6.3", EOL: "2024-01-31", Support: "2024-01-31"},
		},
	},
}

// frameworkNameAliases maps common spellings to canonical catalog names. Only
// unambiguous spellings are listed: a bare "spring" or "jboss" could name
// several products, so those stay unknown rather than guessed.
var frameworkNameAliases = map[string]string{
	"tomcat": "tomcat", "apache-tomcat": "tomcat", "apache tomcat": "tomcat",
	"struts": "struts", "struts2": "struts", "struts 2": "struts",
	"apache-struts": "struts", "apache struts": "struts",
	"spring-framework": "spring-framework", "spring framework": "spring-framework",
	"seam": "jboss-seam", "jboss-seam": "jboss-seam", "jboss seam": "jboss-seam",
	"jboss-eap": "jboss-eap", "jboss eap": "jboss-eap",
	"jboss enterprise application platform": "jboss-eap",
	"laravel":                               "laravel", "symfony": "symfony",
}

// canonicalFrameworkName resolves a declared framework name to its catalog
// entry, or reports it unmapped. Lookup is exact after lowercasing so
// near-miss strings (for example "tomcat7-extra") stay unknown.
func canonicalFrameworkName(name string) (frameworkCatalogEntry, bool) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	canonical, ok := frameworkNameAliases[normalized]
	if !ok {
		return frameworkCatalogEntry{}, false
	}
	entry, ok := frameworkCatalog[canonical]
	return entry, ok
}

// ResolveFrameworkEOL joins one declared framework or servlet-container
// version with the curated catalog. Unmapped names, missing cycles, and
// versions too vague to pick a cycle all yield unknown, mirroring Resolve.
func ResolveFrameworkEOL(name string, major, minor int, hasMinor bool, now time.Time) FrameworkAnswer {
	ans := FrameworkAnswer{CatalogDate: frameworkCatalogDate}
	ans.CatalogAgeDays, ans.Stale = snapshotAge(frameworkCatalogDate, now)
	ans.Status = StatusUnknown
	entry, ok := canonicalFrameworkName(name)
	if !ok {
		return ans
	}
	ans.Framework = entry.canonical
	ans.Source = entry.source
	ans.Unmaintained = entry.unmaintained
	found, matched := matchCycle(entry.cycles, major, minor, hasMinor)
	if !matched {
		return ans
	}
	ans.Cycle = found.Cycle
	ans.EOLDate = found.EOL
	ans.SupportDate = found.Support
	ans.Status = cycleStatus(found, now)
	return ans
}

// javaVendorCycles maps normalized Java vendor builds to their endoflife.date
// cycles. Only builds with a tracked vendor line are listed: plain "java"
// and unlisted builds have no single vendor line, so major 8 and above stay
// unknown for them rather than guessed.
var javaVendorCycles = map[string]struct {
	source string
	cycles []cycle
}{
	"oracle": {
		source: "endoflife.date/oracle-jdk",
		cycles: []cycle{
			{Cycle: "11", EOL: "2023-09-30"},
			{Cycle: "8", EOL: "2022-03-31"},
			{Cycle: "7", EOL: "2019-07-31"},
			{Cycle: "6", EOL: "2018-12-31"},
		},
	},
	"temurin": {
		source: "endoflife.date/eclipse-temurin",
		cycles: []cycle{
			{Cycle: "17", EOL: "2029-01-31"},
			{Cycle: "11", EOL: "2032-01-31"},
			{Cycle: "8", EOL: "2032-12-31"},
		},
	},
	"corretto": {
		source: "endoflife.date/amazon-corretto",
		cycles: []cycle{
			{Cycle: "17", EOL: "2029-10-31"},
			{Cycle: "11", EOL: "2032-01-31"},
			{Cycle: "8", EOL: "2030-12-31"},
		},
	},
}

// javaBuildAliases maps common vendor-build spellings to catalog keys.
var javaBuildAliases = map[string]string{
	"oracle": "oracle", "oracle-jdk": "oracle", "oracle jdk": "oracle",
	"temurin": "temurin", "eclipse-temurin": "temurin", "eclipse temurin": "temurin",
	"adoptium": "temurin", "adoptopenjdk": "temurin",
	"corretto": "corretto", "amazon-corretto": "corretto", "amazon corretto": "corretto", "amazon": "corretto",
}

// ResolveJavaEOL joins one declared Java major version for a vendor build
// with the curated catalog. Builds at major 7 and below are EOL on every
// tracked vendor line; majors whose support varies by vendor stay unknown
// for unmapped builds instead of guessing.
func ResolveJavaEOL(build string, major int, now time.Time) FrameworkAnswer {
	ans := FrameworkAnswer{CatalogDate: frameworkCatalogDate, Framework: "java"}
	ans.CatalogAgeDays, ans.Stale = snapshotAge(frameworkCatalogDate, now)
	ans.Status = StatusUnknown
	normalized := strings.ToLower(strings.TrimSpace(build))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	key, ok := javaBuildAliases[normalized]
	if !ok {
		if major <= 7 {
			entry := javaVendorCycles["oracle"]
			ans.Framework = "java (oracle)"
			ans.Source = entry.source
			found, matched := matchCycle(entry.cycles, major, 0, false)
			if !matched {
				return ans
			}
			ans.Cycle = found.Cycle
			ans.EOLDate = found.EOL
			ans.Status = cycleStatus(found, now)
		}
		return ans
	}
	entry := javaVendorCycles[key]
	ans.Framework = "java (" + key + ")"
	ans.Source = entry.source
	found, matched := matchCycle(entry.cycles, major, 0, false)
	if !matched {
		// No vendor ships Java 7 or below anymore and every tracked line
		// ended them, so a declaration at those majors stays EOL even on
		// builds whose tables never carried them. The answer then cites
		// the oracle table it actually resolved — never the caller's
		// build alongside another vendor's dates.
		if major > 7 {
			return ans
		}
		entry = javaVendorCycles["oracle"]
		ans.Framework = "java (oracle)"
		ans.Source = entry.source
		found, matched = matchCycle(entry.cycles, major, 0, false)
		if !matched {
			return ans
		}
	}
	ans.Cycle = found.Cycle
	ans.EOLDate = found.EOL
	ans.SupportDate = found.Support
	ans.Status = cycleStatus(found, now)
	return ans
}
