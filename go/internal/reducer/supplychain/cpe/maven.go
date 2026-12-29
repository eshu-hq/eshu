// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

type mavenCPERule struct {
	groupID       string
	artifactExact string
	artifactPref  string
	vendor        string
	product       string
	confidence    string
}

var curatedMavenCPERules = []mavenCPERule{
	{groupID: "org.apache.struts", artifactExact: "struts2-core", vendor: "apache", product: "struts", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.struts", artifactExact: "struts-core", vendor: "apache", product: "struts", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.struts", artifactPref: "struts2-", vendor: "apache", product: "struts", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.struts", artifactPref: "struts-", vendor: "apache", product: "struts", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.struts.xwork", artifactExact: "xwork-core", vendor: "apache", product: "struts", confidence: ConfidenceCPEExact},
	{groupID: "struts", artifactExact: "struts", vendor: "apache", product: "struts", confidence: ConfidenceCPEMapped},

	{groupID: "org.jboss.seam", artifactExact: "jboss-seam", vendor: "redhat", product: "jboss_seam", confidence: ConfidenceCPEExact},
	{groupID: "org.jboss.seam", artifactExact: "jboss-seam", vendor: "jboss", product: "seam", confidence: ConfidenceCPEExact},
	{groupID: "org.jboss.seam", artifactPref: "jboss-seam-", vendor: "redhat", product: "jboss_seam", confidence: ConfidenceCPEExact},
	{groupID: "org.jboss.seam", artifactPref: "jboss-seam-", vendor: "jboss", product: "seam", confidence: ConfidenceCPEExact},

	{groupID: "org.apache.shindig", artifactExact: "shindig", vendor: "apache", product: "shindig", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.shindig", artifactPref: "shindig-", vendor: "apache", product: "shindig", confidence: ConfidenceCPEExact},

	{groupID: "org.apache.tomcat", artifactExact: "tomcat-catalina", vendor: "apache", product: "tomcat", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.tomcat", artifactExact: "tomcat-coyote", vendor: "apache", product: "tomcat", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.tomcat", artifactExact: "tomcat", vendor: "apache", product: "tomcat", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.tomcat", artifactPref: "tomcat-", vendor: "apache", product: "tomcat", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.tomcat.embed", artifactPref: "tomcat-embed-", vendor: "apache", product: "tomcat", confidence: ConfidenceCPEExact},

	{groupID: "org.apache.logging.log4j", artifactExact: "log4j-core", vendor: "apache", product: "log4j", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.logging.log4j", artifactExact: "log4j-api", vendor: "apache", product: "log4j", confidence: ConfidenceCPEExact},
	{groupID: "log4j", artifactExact: "log4j", vendor: "apache", product: "log4j", confidence: ConfidenceCPEMapped},

	{groupID: "org.springframework", artifactPref: "spring-", vendor: "pivotal_software", product: "spring_framework", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework", artifactPref: "spring-", vendor: "vmware", product: "spring_framework", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework", artifactPref: "spring-", vendor: "springsource", product: "spring_framework", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework.boot", artifactExact: "spring-boot", vendor: "vmware", product: "spring_boot", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework.boot", artifactPref: "spring-boot-", vendor: "vmware", product: "spring_boot", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework.boot", artifactExact: "spring-boot", vendor: "pivotal_software", product: "spring_boot", confidence: ConfidenceCPEExact},
	{groupID: "org.springframework.boot", artifactPref: "spring-boot-", vendor: "pivotal_software", product: "spring_boot", confidence: ConfidenceCPEExact},

	{groupID: "org.eclipse.jetty", artifactExact: "jetty-server", vendor: "eclipse", product: "jetty", confidence: ConfidenceCPEExact},
	{groupID: "org.eclipse.jetty", artifactPref: "jetty-", vendor: "eclipse", product: "jetty", confidence: ConfidenceCPEExact},
	{groupID: "org.mortbay.jetty", artifactExact: "jetty", vendor: "eclipse", product: "jetty", confidence: ConfidenceCPEMapped},
	{groupID: "org.mortbay.jetty", artifactExact: "jetty", vendor: "mortbay", product: "jetty", confidence: ConfidenceCPEMapped},

	{groupID: "org.wildfly", artifactPref: "wildfly-", vendor: "redhat", product: "wildfly", confidence: ConfidenceCPEExact},
	{groupID: "org.jboss.as", artifactPref: "jboss-as-", vendor: "redhat", product: "jboss_application_server", confidence: ConfidenceCPEExact},
	{groupID: "org.jboss.as", artifactPref: "jboss-as-", vendor: "jboss", product: "jboss_application_server", confidence: ConfidenceCPEExact},

	{groupID: "commons-collections", artifactExact: "commons-collections", vendor: "apache", product: "commons_collections", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.commons", artifactExact: "commons-collections4", vendor: "apache", product: "commons_collections", confidence: ConfidenceCPEExact},
	{groupID: "commons-text", artifactExact: "commons-text", vendor: "apache", product: "commons_text", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.commons", artifactExact: "commons-text", vendor: "apache", product: "commons_text", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.commons", artifactExact: "commons-compress", vendor: "apache", product: "commons_compress", confidence: ConfidenceCPEExact},
	{groupID: "commons-io", artifactExact: "commons-io", vendor: "apache", product: "commons_io", confidence: ConfidenceCPEExact},

	{groupID: "com.fasterxml.jackson.core", artifactExact: "jackson-databind", vendor: "fasterxml", product: "jackson-databind", confidence: ConfidenceCPEExact},
	{groupID: "com.fasterxml.jackson.core", artifactExact: "jackson-databind", vendor: "fasterxml", product: "jackson_databind", confidence: ConfidenceCPEExact},
	{groupID: "org.yaml", artifactExact: "snakeyaml", vendor: "snakeyaml_project", product: "snakeyaml", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.shiro", artifactPref: "shiro-", vendor: "apache", product: "shiro", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.solr", artifactPref: "solr-", vendor: "apache", product: "solr", confidence: ConfidenceCPEExact},
	{groupID: "org.apache.camel", artifactPref: "camel-", vendor: "apache", product: "camel", confidence: ConfidenceCPEExact},
	{groupID: "io.netty", artifactPref: "netty-", vendor: "netty", product: "netty", confidence: ConfidenceCPEExact},
	{groupID: "com.google.guava", artifactExact: "guava", vendor: "google", product: "guava", confidence: ConfidenceCPEExact},
	{groupID: "com.google.code.gson", artifactExact: "gson", vendor: "google", product: "gson", confidence: ConfidenceCPEExact},
	{groupID: "ch.qos.logback", artifactPref: "logback-", vendor: "qos", product: "logback", confidence: ConfidenceCPEExact},
}

var curatedLookupCoordsByVendorProduct = map[string][]string{
	"apache:struts":                     {"org.apache.struts:struts2-core", "org.apache.struts:struts-core", "org.apache.struts.xwork:xwork-core", "struts:struts"},
	"redhat:jboss_seam":                 {"org.jboss.seam:jboss-seam"},
	"jboss:seam":                        {"org.jboss.seam:jboss-seam"},
	"apache:shindig":                    {"org.apache.shindig:shindig-server", "org.apache.shindig:shindig-common", "org.apache.shindig:shindig"},
	"apache:tomcat":                     {"org.apache.tomcat:tomcat-catalina", "org.apache.tomcat:tomcat-coyote", "org.apache.tomcat.embed:tomcat-embed-core", "org.apache.tomcat:tomcat"},
	"apache:log4j":                      {"org.apache.logging.log4j:log4j-core", "org.apache.logging.log4j:log4j-api", "log4j:log4j"},
	"pivotal_software:spring_framework": {"org.springframework:spring-core", "org.springframework:spring-web", "org.springframework:spring-webmvc", "org.springframework:spring-context"},
	"vmware:spring_framework":           {"org.springframework:spring-core", "org.springframework:spring-web", "org.springframework:spring-webmvc", "org.springframework:spring-context"},
	"springsource:spring_framework":     {"org.springframework:spring-core", "org.springframework:spring-web", "org.springframework:spring-webmvc"},
	"vmware:spring_boot":                {"org.springframework.boot:spring-boot", "org.springframework.boot:spring-boot-starter-web"},
	"pivotal_software:spring_boot":      {"org.springframework.boot:spring-boot", "org.springframework.boot:spring-boot-starter-web"},
	"eclipse:jetty":                     {"org.eclipse.jetty:jetty-server", "org.eclipse.jetty:jetty-http", "org.mortbay.jetty:jetty"},
	"mortbay:jetty":                     {"org.mortbay.jetty:jetty"},
	"redhat:wildfly":                    {"org.wildfly:wildfly-core"},
	"redhat:jboss_application_server":   {"org.jboss.as:jboss-as-server"},
	"jboss:jboss_application_server":    {"org.jboss.as:jboss-as-server"},
	"apache:commons_collections":        {"commons-collections:commons-collections", "org.apache.commons:commons-collections4"},
	"apache:commons_text":               {"commons-text:commons-text", "org.apache.commons:commons-text"},
	"apache:commons_compress":           {"org.apache.commons:commons-compress"},
	"apache:commons_io":                 {"commons-io:commons-io"},
	"fasterxml:jackson-databind":        {"com.fasterxml.jackson.core:jackson-databind"},
	"fasterxml:jackson_databind":        {"com.fasterxml.jackson.core:jackson-databind"},
	"snakeyaml_project:snakeyaml":       {"org.yaml:snakeyaml"},
	"apache:shiro":                      {"org.apache.shiro:shiro-core", "org.apache.shiro:shiro-web"},
	"apache:solr":                       {"org.apache.solr:solr-core"},
	"apache:camel":                      {"org.apache.camel:camel-core"},
	"netty:netty":                       {"io.netty:netty-all", "io.netty:netty-handler"},
	"google:guava":                      {"com.google.guava:guava"},
	"google:gson":                       {"com.google.code.gson:gson"},
	"qos:logback":                       {"ch.qos.logback:logback-classic", "ch.qos.logback:logback-core"},
}

var genericMavenArtifacts = map[string]struct{}{
	"core": {}, "server": {}, "api": {}, "common": {}, "commons": {},
	"client": {}, "util": {}, "utils": {}, "app": {}, "base": {},
	"plugin": {}, "lib": {}, "model": {}, "test": {}, "runtime": {},
	"impl": {}, "shared": {}, "parent": {}, "bom": {}, "service": {},
}

// SplitMavenCoordinate extracts (groupID, artifactID) from a Maven/Gradle/sbt
// manifest dependency, rejecting bare vendor-less coordinates.
func SplitMavenCoordinate(dep correlation.PackageManifestDependency) (groupID, artifactID string, ok bool) {
	if packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(dep.PackageManager)) != packageidentity.EcosystemMaven {
		return "", "", false
	}
	rawName := strings.TrimSpace(dep.DependencyName)
	ns := strings.TrimSpace(dep.PackageNamespace)
	if rawName == "" {
		return "", "", false
	}
	if strings.Contains(rawName, ":") {
		parts := strings.SplitN(rawName, ":", 3)
		groupID = strings.ToLower(strings.TrimSpace(parts[0]))
		artifactID = strings.ToLower(strings.TrimSpace(parts[1]))
	} else if strings.Contains(rawName, "/") {
		parts := strings.SplitN(rawName, "/", 2)
		groupID = strings.ToLower(strings.TrimSpace(parts[0]))
		artifactID = strings.ToLower(strings.TrimSpace(parts[1]))
	} else if ns != "" {
		groupID = strings.ToLower(ns)
		artifactID = strings.ToLower(rawName)
	}
	if groupID == "" || artifactID == "" {
		return "", "", false
	}
	return groupID, artifactID, true
}

// MatchMavenDependency matches one Maven-family manifest dependency against an
// NVD CPE affected-product record using curated GAV-to-CPE and strict
// anti-collision reverse-DNS rules.
func MatchMavenDependency(
	dep correlation.PackageManifestDependency,
	product supplychainmodel.AffectedProduct,
) (Match, bool) {
	if !product.Vulnerable || product.Negated() {
		return Match{}, false
	}
	groupID, artifactID, ok := SplitMavenCoordinate(dep)
	if !ok {
		return Match{}, false
	}
	parsed, ok := ParseCPE23(product.Criteria)
	if !ok {
		return Match{}, false
	}
	return MatchMavenDependencyParsed(dep, groupID, artifactID, product, parsed)
}

// MatchMavenDependencyParsed matches one pre-split Maven dependency against an
// already-parsed affected-product CPE 2.3 record.
func MatchMavenDependencyParsed(
	dep correlation.PackageManifestDependency,
	groupID string,
	artifactID string,
	product supplychainmodel.AffectedProduct,
	parsed CPE23,
) (Match, bool) {
	if !product.Vulnerable || product.Negated() || groupID == "" || artifactID == "" {
		return Match{}, false
	}
	if !cpeTargetsApplicationJava(parsed) {
		return Match{}, false
	}

	confidence, matched := matchMavenGAVToCPE(groupID, artifactID, parsed)
	if !matched {
		return Match{}, false
	}

	observed := strings.TrimSpace(dep.ObservedVersion)
	if observed == "" {
		observed = strings.TrimSpace(dep.InstalledVersion)
	}
	status, reason, vulnRange, fixedVer, ok := evaluateVersion(
		observed,
		parsed,
		product,
		"maven_cpe_version_range_match",
		"maven_cpe_exact_match",
		"maven_cpe_known_fixed",
		"maven_cpe_product_match",
	)
	if !ok {
		return Match{}, false
	}
	return Match{
		Product:         product,
		CPE:             parsed,
		Vendor:          parsed.Vendor,
		ProductName:     parsed.Product,
		ObservedVersion: observed,
		RequestedRange:  strings.TrimSpace(dep.RequestedRange),
		FixedVersion:    fixedVer,
		VulnerableRange: vulnRange,
		MatchReason:     reason,
		Status:          status,
		Confidence:      confidence,
	}, true
}

func cpeTargetsApplicationJava(spec CPE23) bool {
	if spec.Part != "" && spec.Part != "*" && spec.Part != "-" && spec.Part != "a" {
		return false
	}
	switch spec.TargetSW {
	case "", "*", "-", "java", "maven", "jvm":
		return true
	default:
		return false
	}
}

func matchMavenGAVToCPE(groupID, artifactID string, spec CPE23) (string, bool) {
	cpeVendor := normalizeToken(spec.Vendor)
	cpeProduct := normalizeToken(spec.Product)
	for _, rule := range curatedMavenCPERules {
		if rule.groupID != groupID {
			continue
		}
		if rule.artifactExact != "" && artifactID != rule.artifactExact {
			continue
		}
		if rule.artifactPref != "" && !strings.HasPrefix(artifactID, rule.artifactPref) {
			continue
		}
		if normalizeToken(rule.vendor) == cpeVendor && normalizeToken(rule.product) == cpeProduct {
			return rule.confidence, true
		}
	}

	if _, isGeneric := genericMavenArtifacts[artifactID]; isGeneric {
		return "", false
	}
	if !groupMatchesCPEVendor(groupID, cpeVendor) {
		return "", false
	}
	if normalizeToken(artifactID) == cpeProduct {
		return ConfidenceCPEExact, true
	}
	return "", false
}

var canonicalVendorRootTLD = map[string]string{
	"apache":                     "org",
	"apache_software_foundation": "org",
	"eclipse":                    "org",
	"jboss":                      "org",
	"hibernate":                  "org",
	"postgresql":                 "org",
	"bouncycastle":               "org",
	"keycloak":                   "org",
	"mockito":                    "org",
	"junit":                      "org",
	"slf4j":                      "org",
	"snakeyaml_project":          "org",
	"google":                     "com",
	"fasterxml":                  "com",
	"microsoft":                  "com",
	"oracle":                     "com",
	"amazon":                     "com",
	"netty":                      "io",
}

func groupMatchesCPEVendor(groupID, cpeVendor string) bool {
	segs := strings.Split(groupID, ".")
	if len(segs) < 2 {
		return normalizeToken(groupID) == cpeVendor
	}
	tld := strings.ToLower(segs[0])
	switch tld {
	case "org", "com", "net", "io", "dev", "edu":
		if canonicalTLD, restricted := canonicalVendorRootTLD[cpeVendor]; restricted && tld != canonicalTLD {
			return false
		}
		return normalizeToken(segs[1]) == cpeVendor
	default:
		return normalizeToken(tld) == cpeVendor
	}
}

// CandidateMavenCoordinates returns candidate groupId:artifactId pairs to load
// Maven-family manifest dependencies for affected CPE product records.
func CandidateMavenCoordinates(products []supplychainmodel.AffectedProduct) []string {
	var out []string
	for _, product := range products {
		if !product.Vulnerable || product.Negated() {
			continue
		}
		spec, ok := ParseCPE23(product.Criteria)
		if !ok || !cpeTargetsApplicationJava(spec) {
			continue
		}
		key := spec.Vendor + ":" + spec.Product
		out = append(out, curatedLookupCoordsByVendorProduct[key]...)
		if _, generic := genericMavenArtifacts[strings.ReplaceAll(spec.Product, "_", "-")]; !generic {
			hyp := strings.ReplaceAll(spec.Product, "_", "-")
			out = append(out, spec.Vendor+":"+hyp)
			if canonicalTLD, restricted := canonicalVendorRootTLD[normalizeToken(spec.Vendor)]; restricted {
				out = append(out,
					canonicalTLD+"."+spec.Vendor+":"+hyp,
					canonicalTLD+"."+spec.Vendor+"."+hyp+":"+hyp,
				)
			} else {
				out = append(out,
					"org."+spec.Vendor+":"+hyp,
					"com."+spec.Vendor+":"+hyp,
					"io."+spec.Vendor+":"+hyp,
					"org."+spec.Vendor+"."+hyp+":"+hyp,
				)
			}
		}
	}
	return uniqueSorted(out)
}

func mavenVendorProducts(groupID, artifactID string) ([]string, bool) {
	if groupID == "" || artifactID == "" {
		return nil, false
	}
	var pairs []string
	for _, rule := range curatedMavenCPERules {
		if rule.groupID != groupID {
			continue
		}
		if rule.artifactExact != "" && artifactID != rule.artifactExact {
			continue
		}
		if rule.artifactPref != "" && !strings.HasPrefix(artifactID, rule.artifactPref) {
			continue
		}
		pairs = append(pairs, rule.vendor+":"+rule.product)
	}
	if len(pairs) > 0 {
		return pairs, true
	}
	if _, isGeneric := genericMavenArtifacts[artifactID]; isGeneric {
		return nil, false
	}
	segs := strings.Split(groupID, ".")
	var vendor string
	if len(segs) == 1 {
		vendor = segs[0]
	} else {
		switch strings.ToLower(segs[0]) {
		case "org", "com", "net", "io", "dev", "edu":
			vendor = segs[1]
		default:
			vendor = segs[0]
		}
	}
	normVendor := normalizeToken(vendor)
	if normVendor == "" {
		return nil, false
	}
	if len(segs) >= 2 {
		if canonicalTLD, restricted := canonicalVendorRootTLD[normVendor]; restricted && strings.ToLower(segs[0]) != canonicalTLD {
			return nil, false
		}
	}
	return []string{normVendor + ":" + artifactID, normVendor + ":" + normalizeToken(artifactID)}, false
}

// MavenDependencyProductKeys returns the canonical ProductKey values that a
// split Maven dependency (groupID, artifactID) can match.
func MavenDependencyProductKeys(groupID, artifactID string) []string {
	rawPairs, _ := mavenVendorProducts(groupID, artifactID)
	if len(rawPairs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(rawPairs))
	for _, raw := range rawPairs {
		vendor, product, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		keys = append(keys, ProductKey(vendor, product))
	}
	return uniqueSorted(keys)
}

// WildcardProbesForMavenDependency returns canonical 13-segment CPE 2.3 wildcard
// criteria probes for one Maven-family manifest dependency.
func WildcardProbesForMavenDependency(dep correlation.PackageManifestDependency) []string {
	groupID, artifactID, ok := SplitMavenCoordinate(dep)
	if !ok {
		return nil
	}
	rawPairs, _ := mavenVendorProducts(groupID, artifactID)
	if len(rawPairs) == 0 {
		return nil
	}
	observed := normalizeCPEProbeVersion(dep.ObservedVersion)
	if observed == "" {
		observed = normalizeCPEProbeVersion(dep.InstalledVersion)
	}
	capPerPair := 1
	if observed != "" {
		capPerPair = 2
	}
	out := make([]string, 0, len(rawPairs)*capPerPair)
	for _, raw := range rawPairs {
		vendor, product, hasSep := strings.Cut(raw, ":")
		if !hasSep {
			continue
		}
		out = append(out, formatWildcardCPE23(vendor, product))
		if observed != "" {
			out = append(out, formatVersionCPE23(vendor, product, observed))
		}
	}
	return uniqueSorted(out)
}
