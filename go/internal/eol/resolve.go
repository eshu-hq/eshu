// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"fmt"
	"strings"
	"time"
)

// Statuses a declaration can resolve to. Missing data is never read as
// supported: anything the snapshot cannot place yields StatusUnknown.
const (
	// StatusSupported marks a cycle still within its support window, or a
	// rolling release whose eol is false.
	StatusSupported = "supported"
	// StatusEOL marks a cycle past its end-of-life day.
	StatusEOL = "eol"
	// StatusSupportEnding marks a cycle past its end of active support but
	// before its end-of-life day.
	StatusSupportEnding = "support-ending"
	// StatusUnknown marks a declaration the snapshot cannot place: an
	// unmapped runtime, a missing product file or cycle, or a version too
	// vague to pick a cycle.
	StatusUnknown = "unknown"
)

// Maintenance statuses for downstream eol_risk consumers.
const (
	// MaintenanceActive marks a cycle within active support or rolling maintenance.
	MaintenanceActive = "active"
	// MaintenanceSecurityOnly marks a cycle past active support but before EOL.
	MaintenanceSecurityOnly = "security-only"
	// MaintenanceEOL marks a cycle past its end-of-life day.
	MaintenanceEOL = "eol"
	// MaintenanceUnmaintained marks a cycle from a retired or abandoned line.
	MaintenanceUnmaintained = "unmaintained"
	// MaintenanceUnknown marks a declaration that could not be resolved.
	MaintenanceUnknown = "unknown"
)

// runtimeSlug maps an Eshu canonical runtime to its endoflife.date slug.
// Java and its vendor builds are handled separately via lookupJavaRuntime;
// curated frameworks and servlet containers are resolved via Snapshot.catalog.
var runtimeSlug = map[string]string{
	"node":      "nodejs",
	"nodejs":    "nodejs",
	"go":        "go",
	"python":    "python",
	"ruby":      "ruby",
	"php":       "php",
	"rust":      "rust",
	"terraform": "terraform",
	"dotnet":    "dotnet",
}

// Answer is the join of one declared runtime, Java vendor build, or framework
// version with the vendored snapshot and curated catalog.
type Answer struct {
	// Status is one of the Status constants.
	Status string `json:"status"`
	// Cycle is the matched endoflife.date or catalog cycle, empty when unknown.
	Cycle string `json:"cycle,omitempty"`
	// SnapshotDate is the UTC day of the vendored fetch, YYYY-MM-DD.
	SnapshotDate string `json:"snapshot_date"`
	// SnapshotAgeDays is whole days from the snapshot to the query clock,
	// clamped at zero so a future-dated snapshot never reports negative age.
	SnapshotAgeDays int `json:"snapshot_age_days"`
	// Stale is true when the snapshot is past its refresh window.
	Stale bool `json:"stale"`
	// EOLDate is the end-of-life day (YYYY-MM-DD) when known.
	EOLDate string `json:"eol_date,omitempty"`
	// SupportDate is the end-of-active-support day (YYYY-MM-DD) when known.
	SupportDate string `json:"support_date,omitempty"`
	// MaintenanceStatus classifies lifecycle maintenance: active,
	// security-only, eol, unmaintained, or unknown.
	MaintenanceStatus string `json:"maintenance_status,omitempty"`
	// Product is the canonical normalized product slug (for example, "java",
	// "nodejs", "tomcat", "seam", "struts", "shindig").
	Product string `json:"product,omitempty"`
	// Vendor is the normalized vendor slug when applicable (for example,
	// "corretto", "temurin", "openjdk", "oracle").
	Vendor string `json:"vendor,omitempty"`
	// Reason is a short explainable summary for eol_risk consumers.
	Reason string `json:"reason,omitempty"`
}

// Resolve joins one declared version against the snapshot. major is the
// declared major version; minor and hasMinor carry the declared minor, which
// is absent for a partial such as "20" or "3". now is the query clock. The
// function performs no I/O and therefore no network access.
//
// In addition to the eight endoflife.date runtimes, Resolve accepts "java"
// and Java vendor aliases (including legacy 1.x versions passed as major=1,
// minor=6..8) as well as curated frameworks loaded into sn (such as "tomcat").
// ResolveDefault joins one declared version against the process-cached
// embedded snapshot at now without re-parsing embedded files on every call.
func ResolveDefault(runtime string, major, minor int, hasMinor bool, now time.Time) Answer {
	return Resolve(defaultSnapshot(), runtime, major, minor, hasMinor, now)
}

func asciiLowerTrimmed(s string) string {
	trimmed := strings.TrimSpace(s)
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] >= 'A' && trimmed[i] <= 'Z' {
			return strings.ToLower(trimmed)
		}
	}
	return trimmed
}

func Resolve(sn Snapshot, runtime string, major, minor int, hasMinor bool, now time.Time) Answer {
	ans := newUnknownAnswerForSnapshot(sn, now)
	if sn.loadErr != nil {
		return ans
	}
	norm := asciiLowerTrimmed(runtime)

	if vendor, isJava := lookupJavaRuntime(norm); isJava {
		ans.Product = "java"
		ans.Vendor = vendor
		if major == 1 {
			if !hasMinor || minor < 1 || minor > 8 {
				ans.Reason = "ambiguous or invalid java 1.x version"
				return ans
			}
			major = minor
		}
		if major <= 0 {
			ans.Reason = "invalid java major version"
			return ans
		}
		return resolveJavaMajor(sn, vendor, major, now)
	}

	if slug, ok := runtimeSlug[norm]; ok {
		ans.Product = slug
		found, matched := matchCycle(sn.Products[slug], major, minor, hasMinor)
		if !matched {
			ans.Reason = "no matching cycle in snapshot"
			return ans
		}
		return populateAnswer(ans, found, now)
	}

	if fp, ok := sn.catalog.lookupFramework(norm); ok {
		ans.Product = fp.slug
		found, matched := matchFrameworkCycle(fp.cycles, major, minor, hasMinor)
		if !matched {
			ans.Reason = "no matching cycle in catalog"
			return ans
		}
		return populateAnswer(ans, found, now)
	}

	ans.Reason = "unmapped runtime"
	return ans
}

func newUnknownAnswerForSnapshot(sn Snapshot, now time.Time) Answer {
	age, stale := snapshotAgeForSnapshot(sn, now)
	ans := Answer{
		Status:            StatusUnknown,
		MaintenanceStatus: MaintenanceUnknown,
		SnapshotDate:      sn.Date,
		SnapshotAgeDays:   age,
		Stale:             stale,
	}
	if sn.loadErr != nil {
		ans.Reason = fmt.Sprintf("embedded eol snapshot unavailable: %v", sn.loadErr)
	}
	return ans
}

func populateAnswer(ans Answer, found cycle, now time.Time) Answer {
	status := cycleStatus(found, now)
	ans.Status = status
	ans.Cycle = found.Cycle
	ans.EOLDate = found.EOL
	ans.SupportDate = found.Support
	ans.MaintenanceStatus = maintenanceForCycle(status, found)
	ans.Reason = reasonForCycle(ans.Product, ans.Vendor, status, found)
	return ans
}

func maintenanceForCycle(status string, found cycle) string {
	switch status {
	case StatusSupported:
		return MaintenanceActive
	case StatusSupportEnding:
		return MaintenanceSecurityOnly
	case StatusEOL:
		if found.Unmaintained {
			return MaintenanceUnmaintained
		}
		return MaintenanceEOL
	default:
		return MaintenanceUnknown
	}
}

func reasonForCycle(product, vendor, status string, found cycle) string {
	if found.Reason != "" && (status == StatusEOL || found.Unmaintained) {
		return found.Reason
	}
	label := product
	if vendor != "" {
		label = product + " (" + vendor + ")"
	}
	switch status {
	case StatusSupported:
		if found.EOLFalse {
			return label + " " + found.Cycle + " is actively maintained"
		}
		return label + " " + found.Cycle + " is supported until " + found.EOL
	case StatusSupportEnding:
		return label + " " + found.Cycle + " active support ended " + found.Support + "; security-only until " + found.EOL
	case StatusEOL:
		return label + " " + found.Cycle + " reached end-of-life on " + found.EOL
	default:
		return label + " " + found.Cycle + " is missing an eol date"
	}
}

// matchCycle picks the cycle a declared version belongs to. A cycle name is
// major or major.minor; the declaration must supply at least that many
// components and agree on every one, so a bare "3" never picks between
// "3.12" and "3.13".
func matchCycle(cycles []cycle, major, minor int, hasMinor bool) (cycle, bool) {
	for _, c := range cycles {
		var cMaj, cMin int
		var cHasMinor, ok bool
		if c.cycleParsed {
			cMaj, cMin, cHasMinor, ok = c.cycleMajor, c.cycleMinor, c.cycleHasMinor, true
		} else {
			cMaj, cMin, cHasMinor, ok = parseCycleKey(c.Cycle)
		}
		if !ok || cMaj != major {
			continue
		}
		if cHasMinor && (!hasMinor || cMin != minor) {
			continue
		}
		return c, true
	}
	return cycle{}, false
}

// cycleStatus reads one matched cycle at the query clock. A rolling release
// (eol false) is supported; otherwise the eol day ends support and the
// support day, when the product publishes one, opens the support-ending
// window. An unparseable or missing eol day is unknown, never supported.
func cycleStatus(c cycle, now time.Time) string {
	if c.EOLFalse {
		return StatusSupported
	}
	eolNextDay := c.eolNextDay
	if !c.eolValid {
		eol, err := time.Parse(dateLayout, c.EOL)
		if err != nil {
			return StatusUnknown
		}
		eolNextDay = eol.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	}
	today := now.UTC().Truncate(24 * time.Hour)
	if !today.Before(eolNextDay) {
		return StatusEOL
	}
	if c.Support != "" {
		if c.supportValid {
			if !today.Before(c.supportNextDay) {
				return StatusSupportEnding
			}
		} else if support, err := time.Parse(dateLayout, c.Support); err == nil {
			if !today.Before(support.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)) {
				return StatusSupportEnding
			}
		}
	}
	return StatusSupported
}

func snapshotAgeForSnapshot(sn Snapshot, now time.Time) (int, bool) {
	if sn.dateValid {
		days := int(now.UTC().Truncate(24*time.Hour).Sub(sn.dateTime) / (24 * time.Hour))
		if days < 0 {
			days = 0
		}
		return days, days > RefreshWindowDays
	}
	return snapshotAge(sn.Date, now)
}

// snapshotAge returns whole days from the snapshot day to the query clock
// with future dates clamped at zero, plus whether the snapshot is past its
// refresh window. A date that cannot parse is treated as maximally stale:
// unreadable provenance must attract attention, never look fresh.
func snapshotAge(date string, now time.Time) (int, bool) {
	day, err := time.Parse(dateLayout, date)
	if err != nil {
		return 0, true
	}
	days := int(now.UTC().Truncate(24*time.Hour).Sub(day.UTC()).Hours() / 24)
	if days < 0 {
		days = 0
	}
	return days, days > RefreshWindowDays
}

// NormalizeSSMProduct maps OS/SSM package names (such as "python3",
// "python3.8", "nodejs18", or "golang") to the canonical product slug
// understood by ResolveProduct and ResolveFrameworkEOL so reducer producers
// and query surfaces classify SSM host inventory identically.
func NormalizeSSMProduct(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case lower == "python3" || strings.HasPrefix(lower, "python3."):
		return "python"
	case strings.HasPrefix(lower, "nodejs"):
		return "nodejs"
	case lower == "golang":
		return "go"
	default:
		return lower
	}
}
