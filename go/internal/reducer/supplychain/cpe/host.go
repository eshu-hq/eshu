// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

type hostCPETarget struct {
	vendor  string
	product string
}

var exactHostPackageTargets = map[string]hostCPETarget{
	"apache-tomcat":  {vendor: "apache", product: "tomcat"},
	"tomcat":         {vendor: "apache", product: "tomcat"},
	"tomcat7":        {vendor: "apache", product: "tomcat"},
	"tomcat8":        {vendor: "apache", product: "tomcat"},
	"tomcat9":        {vendor: "apache", product: "tomcat"},
	"tomcat10":       {vendor: "apache", product: "tomcat"},
	"tomcat11":       {vendor: "apache", product: "tomcat"},
	"apache2":        {vendor: "apache", product: "http_server"},
	"httpd":          {vendor: "apache", product: "http_server"},
	"nginx":          {vendor: "nginx", product: "nginx"},
	"openssl":        {vendor: "openssl", product: "openssl"},
	"openssh":        {vendor: "openbsd", product: "openssh"},
	"openssh-server": {vendor: "openbsd", product: "openssh"},
	"wildfly":        {vendor: "redhat", product: "wildfly"},
	"jetty":          {vendor: "eclipse", product: "jetty"},
}

var hostAppNamesByVendorProduct = map[string][]string{
	"apache:tomcat":      {"apache-tomcat", "tomcat", "tomcat7", "tomcat8", "tomcat9", "tomcat10", "tomcat11"},
	"amazon:corretto":    {"java-1.8.0-amazon-corretto", "java-11-amazon-corretto", "java-17-amazon-corretto", "java-21-amazon-corretto"},
	"openjdk:openjdk":    {"java-1.8.0-openjdk", "java-11-openjdk", "java-17-openjdk", "java-21-openjdk", "openjdk-8", "openjdk-11", "openjdk-17", "openjdk-21"},
	"oracle:openjdk":     {"java-1.8.0-openjdk", "java-11-openjdk", "java-17-openjdk", "java-21-openjdk"},
	"eclipse:temurin":    {"temurin-8-jdk", "temurin-11-jdk", "temurin-17-jdk", "temurin-21-jdk"},
	"apache:http_server": {"apache2", "httpd"},
	"nginx:nginx":        {"nginx"},
	"f5:nginx":           {"nginx"},
	"openssl:openssl":    {"openssl"},
	"openbsd:openssh":    {"openssh", "openssh-server"},
	"redhat:wildfly":     {"wildfly"},
	"eclipse:jetty":      {"jetty"},
}

var hostAppPrefixesByVendorProduct = map[string][]string{
	"apache:tomcat":   {"apache-tomcat-", "tomcat-"},
	"amazon:corretto": {"java-1.8.0-amazon-corretto", "java-8-amazon-corretto", "java-11-amazon-corretto", "java-17-amazon-corretto", "java-21-amazon-corretto", "java-25-amazon-corretto", "amazon-corretto"},
	"openjdk:openjdk": {"java-1.8.0-openjdk", "java-8-openjdk", "java-11-openjdk", "java-17-openjdk", "java-21-openjdk", "java-25-openjdk", "openjdk-"},
	"oracle:openjdk":  {"java-1.8.0-openjdk", "java-8-openjdk", "java-11-openjdk", "java-17-openjdk", "java-21-openjdk", "java-25-openjdk", "openjdk-"},
	"eclipse:temurin": {"temurin-"},
	"oracle:jdk":      {"oracle-jdk", "jdk-"},
	"oracle:java_se":  {"oracle-jdk", "jdk-"},
}

// MatchHostApplication matches an EC2/SSM installed application observation
// against an NVD CPE affected-product record using curated deterministic mappings
// and strict vendor anti-collision checks.
func MatchHostApplication(
	appName string,
	appVersion string,
	product supplychainmodel.AffectedProduct,
) (Match, bool) {
	if !product.Vulnerable || product.Negated() {
		return Match{}, false
	}
	parsed, ok := ParseCPE23(product.Criteria)
	if !ok {
		return Match{}, false
	}
	return MatchHostApplicationParsed(appName, appVersion, product, parsed)
}

// MatchHostApplicationParsed matches an EC2/SSM installed application against an
// already-parsed affected-product CPE 2.3 record.
func MatchHostApplicationParsed(
	appName string,
	appVersion string,
	product supplychainmodel.AffectedProduct,
	parsed CPE23,
) (Match, bool) {
	if !product.Vulnerable || product.Negated() {
		return Match{}, false
	}
	if parsed.Part != "" && parsed.Part != "*" && parsed.Part != "-" && parsed.Part != "a" {
		return Match{}, false
	}

	target, matched := matchHostPackageToCPE(appName, parsed)
	if !matched {
		return Match{}, false
	}
	status, reason, vulnRange, fixedVer, ok := evaluateVersion(
		appVersion,
		parsed,
		product,
		"host_cpe_version_range_match",
		"host_cpe_exact_match",
		"host_cpe_known_fixed",
		"host_cpe_product_match",
	)
	if !ok {
		return Match{}, false
	}
	return Match{
		Product:         product,
		CPE:             parsed,
		Vendor:          target.vendor,
		ProductName:     target.product,
		ObservedVersion: strings.TrimSpace(appVersion),
		FixedVersion:    fixedVer,
		VulnerableRange: vulnRange,
		MatchReason:     reason,
		Status:          status,
		Confidence:      ConfidenceCPEMapped,
	}, true
}

func matchHostPackageToCPE(appName string, spec CPE23) (hostCPETarget, bool) {
	normApp := strings.ToLower(strings.TrimSpace(appName))
	if normApp == "" {
		return hostCPETarget{}, false
	}
	cpeVendor := normalizeToken(spec.Vendor)
	cpeProduct := normalizeToken(spec.Product)

	if target, ok := exactHostPackageTargets[normApp]; ok {
		if normalizeToken(target.vendor) == cpeVendor && normalizeToken(target.product) == cpeProduct {
			return target, true
		}
		if normApp == "nginx" && cpeVendor == "f5" && cpeProduct == "nginx" {
			return hostCPETarget{vendor: "f5", product: "nginx"}, true
		}
		return hostCPETarget{}, false
	}

	// Curated Java vendor package families on Amazon Linux / RHEL / Debian.
	if strings.Contains(normApp, "amazon-corretto") {
		if cpeVendor == "amazon" && cpeProduct == "corretto" {
			return hostCPETarget{vendor: "amazon", product: "corretto"}, true
		}
		return hostCPETarget{}, false
	}
	if strings.HasPrefix(normApp, "java-") && strings.Contains(normApp, "openjdk") ||
		strings.HasPrefix(normApp, "openjdk-") || normApp == "openjdk" {
		if (cpeVendor == "openjdk" || cpeVendor == "oracle") && cpeProduct == "openjdk" {
			return hostCPETarget{vendor: cpeVendor, product: "openjdk"}, true
		}
		return hostCPETarget{}, false
	}
	if strings.Contains(normApp, "temurin") {
		if cpeVendor == "eclipse" && cpeProduct == "temurin" {
			return hostCPETarget{vendor: "eclipse", product: "temurin"}, true
		}
		return hostCPETarget{}, false
	}
	if strings.HasPrefix(normApp, "oracle-jdk") || strings.HasPrefix(normApp, "jdk-") {
		if cpeVendor == "oracle" && (cpeProduct == "jdk" || cpeProduct == "java_se") {
			return hostCPETarget{vendor: "oracle", product: cpeProduct}, true
		}
		return hostCPETarget{}, false
	}
	if strings.HasPrefix(normApp, "apache-tomcat-") || strings.HasPrefix(normApp, "tomcat-") {
		if cpeVendor == "apache" && cpeProduct == "tomcat" {
			return hostCPETarget{vendor: "apache", product: "tomcat"}, true
		}
		return hostCPETarget{}, false
	}
	return hostCPETarget{}, false
}

// CandidateHostApplicationNames returns candidate SSM host application names
// worth loading for NVD CPE affected-product criteria.
func CandidateHostApplicationNames(products []supplychainmodel.AffectedProduct) []string {
	var out []string
	for _, product := range products {
		if !product.Vulnerable || product.Negated() {
			continue
		}
		spec, ok := ParseCPE23(product.Criteria)
		if !ok {
			continue
		}
		key := spec.Vendor + ":" + spec.Product
		out = append(out, hostAppNamesByVendorProduct[key]...)
	}
	return uniqueSorted(out)
}

// CandidateHostApplicationNamePrefixes returns lowercase name prefixes for
// SSM host package families whose observed names carry version/flavor suffixes
// (such as apache-tomcat-8.5.90, tomcat-9, java-11-amazon-corretto-headless,
// or jdk-11).
func CandidateHostApplicationNamePrefixes(products []supplychainmodel.AffectedProduct) []string {
	var out []string
	for _, product := range products {
		if !product.Vulnerable || product.Negated() {
			continue
		}
		spec, ok := ParseCPE23(product.Criteria)
		if !ok {
			continue
		}
		key := spec.Vendor + ":" + spec.Product
		out = append(out, hostAppPrefixesByVendorProduct[key]...)
	}
	return uniqueSorted(out)
}

func hostAppCPEPairs(appName string) []hostCPETarget {
	normApp := strings.ToLower(strings.TrimSpace(appName))
	if normApp == "" {
		return nil
	}
	if target, ok := exactHostPackageTargets[normApp]; ok {
		if normApp == "nginx" {
			return []hostCPETarget{target, {vendor: "f5", product: "nginx"}}
		}
		return []hostCPETarget{target}
	}
	if strings.Contains(normApp, "amazon-corretto") {
		return []hostCPETarget{{vendor: "amazon", product: "corretto"}}
	}
	if strings.HasPrefix(normApp, "java-") && strings.Contains(normApp, "openjdk") ||
		strings.HasPrefix(normApp, "openjdk-") || normApp == "openjdk" {
		return []hostCPETarget{{vendor: "openjdk", product: "openjdk"}, {vendor: "oracle", product: "openjdk"}}
	}
	if strings.Contains(normApp, "temurin") {
		return []hostCPETarget{{vendor: "eclipse", product: "temurin"}}
	}
	if strings.HasPrefix(normApp, "oracle-jdk") || strings.HasPrefix(normApp, "jdk-") {
		return []hostCPETarget{{vendor: "oracle", product: "java_se"}, {vendor: "oracle", product: "jdk"}}
	}
	if strings.HasPrefix(normApp, "apache-tomcat-") || strings.HasPrefix(normApp, "tomcat-") {
		return []hostCPETarget{{vendor: "apache", product: "tomcat"}}
	}
	return nil
}

// HostAppProductKeys returns canonical ProductKey values for an SSM host application name.
func HostAppProductKeys(appName string) []string {
	targets := hostAppCPEPairs(appName)
	if len(targets) == 0 {
		return nil
	}
	out := make([]string, 0, len(targets))
	for _, target := range targets {
		out = append(out, ProductKey(target.vendor, target.product))
	}
	return uniqueSorted(out)
}

// WildcardProbesForAppName returns canonical 13-segment CPE 2.3 wildcard
// criteria probes for an SSM host application name so active-evidence queries
// discover matching NVD CPEs.
func WildcardProbesForAppName(appName string) []string {
	return WildcardProbesForHostApplication(appName, "")
}

// WildcardProbesForHostApplication returns canonical 13-segment CPE 2.3
// wildcard criteria probes plus, when version is non-empty, exact-version
// 13-segment probes so active-evidence queries match both version-range and
// exact-version NVD CPE rows.
func WildcardProbesForHostApplication(appName, version string) []string {
	targets := hostAppCPEPairs(appName)
	if len(targets) == 0 {
		return nil
	}
	normVer := normalizeCPEProbeVersion(version)
	capPerTarget := 1
	if normVer != "" {
		capPerTarget = 2
	}
	probes := make([]string, 0, len(targets)*capPerTarget)
	for _, target := range targets {
		probes = append(probes, formatWildcardCPE23(target.vendor, target.product))
		if normVer != "" {
			probes = append(probes, formatVersionCPE23(target.vendor, target.product, normVer))
		}
	}
	return uniqueSorted(probes)
}
