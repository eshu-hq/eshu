// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type rawCatalog struct {
	JavaVendors map[string][]rawCycle `json:"java_vendors"`
	Frameworks  []rawFramework        `json:"frameworks"`
}

type rawFramework struct {
	Slug    string         `json:"slug"`
	Aliases []string       `json:"aliases"`
	Maven   []rawMavenRule `json:"maven"`
	Cycles  []rawCycle     `json:"cycles"`
}

type rawMavenRule struct {
	GroupID        string `json:"group_id"`
	GroupPrefix    string `json:"group_prefix"`
	ArtifactPrefix string `json:"artifact_prefix"`
}

type frameworkProduct struct {
	slug   string
	cycles []cycle
}

type mavenMatcher struct {
	groupPrefix    string
	artifactPrefix string
	product        *frameworkProduct
}

type catalogData struct {
	javaVendors   map[string][]cycle
	byAlias       map[string]*frameworkProduct
	mavenByGroup  map[string][]mavenMatcher
	mavenPrefixes []mavenMatcher
}

func parseCatalog(body []byte) (*catalogData, error) {
	var raw rawCatalog
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("eol: bad catalog JSON: %w", err)
	}
	cat := &catalogData{
		javaVendors:  make(map[string][]cycle, len(raw.JavaVendors)),
		byAlias:      make(map[string]*frameworkProduct, len(raw.Frameworks)*3),
		mavenByGroup: make(map[string][]mavenMatcher, len(raw.Frameworks)*2),
	}
	for vendor, rawCycles := range raw.JavaVendors {
		normVendor := strings.ToLower(strings.TrimSpace(vendor))
		cycles := make([]cycle, 0, len(rawCycles))
		for _, r := range rawCycles {
			cycles = append(cycles, normalizeCycle(r))
		}
		cat.javaVendors[normVendor] = cycles
	}
	for _, rf := range raw.Frameworks {
		slug := strings.ToLower(strings.TrimSpace(rf.Slug))
		if slug == "" {
			return nil, fmt.Errorf("eol: catalog framework entry missing slug")
		}
		fp := &frameworkProduct{
			slug:   slug,
			cycles: make([]cycle, 0, len(rf.Cycles)),
		}
		for _, r := range rf.Cycles {
			fp.cycles = append(fp.cycles, normalizeCycle(r))
		}
		cat.byAlias[slug] = fp
		for _, alias := range rf.Aliases {
			a := strings.ToLower(strings.TrimSpace(alias))
			if a != "" {
				cat.byAlias[a] = fp
			}
		}
		for _, rule := range rf.Maven {
			m := mavenMatcher{
				groupPrefix:    strings.ToLower(strings.TrimSpace(rule.GroupPrefix)),
				artifactPrefix: strings.ToLower(strings.TrimSpace(rule.ArtifactPrefix)),
				product:        fp,
			}
			gid := strings.ToLower(strings.TrimSpace(rule.GroupID))
			if gid != "" {
				cat.mavenByGroup[gid] = append(cat.mavenByGroup[gid], m)
			} else if m.groupPrefix != "" {
				cat.mavenPrefixes = append(cat.mavenPrefixes, m)
			}
		}
	}
	return cat, nil
}

func (c *catalogData) lookupFramework(product string) (*frameworkProduct, bool) {
	if c == nil {
		return nil, false
	}
	fp, ok := c.byAlias[strings.ToLower(strings.TrimSpace(product))]
	return fp, ok
}

func (c *catalogData) lookupMaven(groupID, artifactID string) (*frameworkProduct, bool) {
	if c == nil {
		return nil, false
	}
	gid := strings.ToLower(strings.TrimSpace(groupID))
	aid := strings.ToLower(strings.TrimSpace(artifactID))
	if gid == "" || aid == "" {
		return nil, false
	}
	if rules, ok := c.mavenByGroup[gid]; ok {
		for _, r := range rules {
			if r.artifactPrefix == "" || strings.HasPrefix(aid, r.artifactPrefix) {
				return r.product, true
			}
		}
	}
	for _, r := range c.mavenPrefixes {
		if strings.HasPrefix(gid, r.groupPrefix) {
			if r.artifactPrefix == "" || strings.HasPrefix(aid, r.artifactPrefix) {
				return r.product, true
			}
		}
	}
	return nil, false
}

// matchFrameworkCycle matches a parsed major/minor version against a curated
// framework's cycles:
//  1. Exact major.minor match when hasMinor is true.
//  2. Exact major-only cycle match (for lines tracked at major granularity
//     such as Seam 2.x, Struts 1.x/6.x, Shindig 2.x, Jetty 9.x).
//  3. When hasMinor is false, a unique "<major>.0" cycle (such as Tomcat 7 ->
//     7.0 or Tomcat 9 -> 9.0) only if no other "<major>.x" cycle exists.
func matchFrameworkCycle(cycles []cycle, major, minor int, hasMinor bool) (cycle, bool) {
	var majorOnly cycle
	var hasMajorOnly bool
	var uniqueZero cycle
	majorMinorCount := 0
	hasZeroMinor := false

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
		if !cHasMinor {
			majorOnly = c
			hasMajorOnly = true
			continue
		}
		majorMinorCount++
		if hasMinor && cMin == minor {
			return c, true
		}
		if cMin == 0 {
			uniqueZero = c
			hasZeroMinor = true
		}
	}
	if hasMajorOnly {
		return majorOnly, true
	}
	if !hasMinor && hasZeroMinor && majorMinorCount == 1 {
		return uniqueZero, true
	}
	return cycle{}, false
}

// parseMajorMinor extracts major and optional minor integers from a version
// string such as "8.5.99", "2.3.1.Final", "5.3.39.RELEASE", "9.4.53.v20231009",
// "7", or "v22.1.0". Ranges, wildcards, placeholders, and non-numeric aliases
// return ok=false.
func parseMajorMinor(version string) (major, minor int, hasMinor, ok bool) {
	v := strings.TrimSpace(version)
	if v == "" || hasForbiddenVersionChars(v) {
		return 0, 0, false, false
	}
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') && isASCIIByteDigit(v[1]) {
		v = v[1:]
	}
	if v == "" || v[len(v)-1] == '+' || v[len(v)-1] == '-' {
		return 0, 0, false, false
	}

	maj, rest, parsed := scanDigits(v)
	if !parsed {
		return 0, 0, false, false
	}
	if rest == "" {
		return maj, 0, false, true
	}
	if rest[0] == '.' {
		minVal, after, minOK := scanDigits(rest[1:])
		if !minOK {
			return 0, 0, false, false
		}
		if !validFrameworkTail(after) {
			return 0, 0, false, false
		}
		return maj, minVal, true, true
	}
	if rest[0] == '-' {
		// Reject bare-major numeric ranges like "2-3".
		if len(rest) < 2 || isASCIIByteDigit(rest[1]) {
			return 0, 0, false, false
		}
		return maj, 0, false, validFrameworkTail(rest)
	}
	if rest[0] == '+' {
		return maj, 0, false, validFrameworkTail(rest)
	}
	return 0, 0, false, false
}

func validFrameworkTail(tail string) bool {
	if tail == "" {
		return true
	}
	if tail[0] != '.' && tail[0] != '-' && tail[0] != '+' {
		return false
	}
	// Reject wildcard segments such as ".x" or ".X".
	for _, seg := range strings.Split(tail[1:], ".") {
		if seg == "" || seg == "x" || seg == "X" {
			return false
		}
	}
	return true
}

// ResolveFramework resolves a framework or servlet container (such as Tomcat,
// JBoss Seam, Apache Struts, Apache Shindig, Spring Framework, Spring Boot,
// Jetty, JBoss AS, or WildFly) against the embedded curated catalog at asOf.
func ResolveFramework(product, version string, asOf time.Time) Answer {
	return resolveFrameworkWithSnapshot(defaultSnapshot(), product, version, asOf)
}

func resolveFrameworkWithSnapshot(sn Snapshot, product, version string, asOf time.Time) Answer {
	ans := newUnknownAnswerForSnapshot(sn, asOf)
	if sn.loadErr != nil {
		return ans
	}
	fp, ok := sn.catalog.lookupFramework(product)
	if !ok {
		ans.Reason = "unmapped framework"
		return ans
	}
	ans.Product = fp.slug
	maj, minVal, hasMinor, parsed := parseMajorMinor(version)
	if !parsed {
		ans.Reason = "version could not be parsed"
		return ans
	}
	found, matched := matchFrameworkCycle(fp.cycles, maj, minVal, hasMinor)
	if !matched {
		ans.Reason = "no matching cycle in catalog"
		return ans
	}
	return populateAnswer(ans, found, asOf)
}

// ResolveMavenCoordinate maps a Maven groupID and artifactID to a curated
// framework or servlet container and resolves version at asOf.
func ResolveMavenCoordinate(groupID, artifactID, version string, asOf time.Time) Answer {
	return resolveMavenCoordinateWithSnapshot(defaultSnapshot(), groupID, artifactID, version, asOf)
}

func resolveMavenCoordinateWithSnapshot(sn Snapshot, groupID, artifactID, version string, asOf time.Time) Answer {
	ans := newUnknownAnswerForSnapshot(sn, asOf)
	if sn.loadErr != nil {
		return ans
	}
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(artifactID) == "" {
		ans.Reason = "incomplete maven coordinate"
		return ans
	}
	fp, ok := sn.catalog.lookupMaven(groupID, artifactID)
	if !ok {
		ans.Reason = "unmapped maven coordinate"
		return ans
	}
	return resolveFrameworkWithSnapshot(sn, fp.slug, version, asOf)
}

// ResolveProduct resolves any supported runtime (including Java with optional
// vendor build normalization) or curated framework/servlet container against
// the embedded snapshot and catalog at asOf.
func ResolveProduct(product, vendor, version string, asOf time.Time) Answer {
	return resolveProductWithSnapshot(defaultSnapshot(), product, vendor, version, asOf)
}

// ResolveVersion resolves a runtime or curated framework version string
// against an explicit Snapshot at asOf.
func ResolveVersion(sn Snapshot, runtime, version string, asOf time.Time) Answer {
	return resolveProductWithSnapshot(sn, runtime, "", version, asOf)
}

func resolveProductWithSnapshot(sn Snapshot, product, vendor, version string, asOf time.Time) Answer {
	if sn.loadErr != nil {
		return newUnknownAnswerForSnapshot(sn, asOf)
	}
	if rtVendor, isJava := lookupJavaRuntime(product); isJava {
		spec, ok := NormalizeJava(product, vendor, version)
		if !ok {
			ans := newUnknownAnswerForSnapshot(sn, asOf)
			ans.Product = "java"
			resolvedVendor := normalizeJavaVendor(vendor)
			if resolvedVendor == "" {
				resolvedVendor = rtVendor
			}
			ans.Vendor = resolvedVendor
			ans.Reason = "java version could not be parsed"
			return ans
		}
		return resolveJavaMajor(sn, spec.Vendor, spec.Major, asOf)
	}

	if slug, ok := runtimeSlug[strings.ToLower(strings.TrimSpace(product))]; ok {
		ans := newUnknownAnswerForSnapshot(sn, asOf)
		ans.Product = slug
		maj, minVal, hasMinor, parsed := parseMajorMinor(version)
		if !parsed {
			ans.Reason = "version could not be parsed"
			return ans
		}
		return Resolve(sn, product, maj, minVal, hasMinor, asOf)
	}

	if sn.catalog != nil {
		if _, ok := sn.catalog.lookupFramework(product); ok {
			return resolveFrameworkWithSnapshot(sn, product, version, asOf)
		}
	}

	ans := newUnknownAnswerForSnapshot(sn, asOf)
	ans.Reason = "unmapped product"
	return ans
}
