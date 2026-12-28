// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lifecycle

import (
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/env/eol"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// FindingMetadata captures additive supply-chain finding metadata persisted inside
// the governed finding payload's provenance map without bumping external schemas.
type FindingMetadata struct {
	EOLRisk             *supplychainmodel.EOLRisk
	SubjectKind         string
	SubjectID           string
	HostInstanceID      string
	MatchConfidenceTier string
}

// FromAnswer converts an eol.Answer into a supplychainmodel.EOLRisk when known.
func FromAnswer(ans eol.Answer) (supplychainmodel.EOLRisk, bool) {
	if ans.Status == "" || ans.Status == eol.StatusUnknown {
		return supplychainmodel.EOLRisk{}, false
	}
	return supplychainmodel.EOLRisk{
		Status:            ans.Status,
		Cycle:             ans.Cycle,
		EOLDate:           ans.EOLDate,
		SupportDate:       ans.SupportDate,
		MaintenanceStatus: ans.MaintenanceStatus,
		Product:           ans.Product,
		Vendor:            ans.Vendor,
		Reason:            ans.Reason,
		SnapshotDate:      ans.SnapshotDate,
		SnapshotAgeDays:   ans.SnapshotAgeDays,
		Stale:             ans.Stale,
	}, true
}

// ResolveArtifact resolves EOL lifecycle status for a Maven coordinate, SBOM
// component/PURL, host application, or declared runtime.
func ResolveArtifact(
	ecosystem string,
	nameOrCoord string,
	purl string,
	observedVersion string,
	asOf time.Time,
) (supplychainmodel.EOLRisk, bool) {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	version := cleanVersion(observedVersion)

	if groupID, artifactID, purlVer, ok := splitMavenPURL(purl); ok {
		v := version
		if v == "" {
			v = cleanVersion(purlVer)
		}
		if risk, matched := FromAnswer(eol.ResolveMavenCoordinate(groupID, artifactID, v, asOf)); matched {
			return risk, true
		}
	}

	if groupID, artifactID, ok := splitMavenName(nameOrCoord); ok {
		if risk, matched := FromAnswer(eol.ResolveMavenCoordinate(groupID, artifactID, version, asOf)); matched {
			return risk, true
		}
	}

	if framework := mapNameToFramework(nameOrCoord); framework != "" {
		v := inferFrameworkVersion(nameOrCoord, version)
		if risk, matched := FromAnswer(eol.ResolveFramework(framework, v, asOf)); matched {
			return risk, true
		}
	}

	if vendor, javaVer, ok := normalizeHostJava(nameOrCoord, version); ok {
		if risk, matched := FromAnswer(eol.ResolveProduct("java", vendor, javaVer, asOf)); matched {
			return risk, true
		}
	}

	if risk, matched := FromAnswer(eol.ResolveProduct(strings.TrimSpace(nameOrCoord), "", version, asOf)); matched {
		return risk, true
	}

	_ = ecosystem
	return supplychainmodel.EOLRisk{}, false
}

// ResolveProductCriteria evaluates EOL risk from CPE 2.3 criteria and an
// observed version when package/coordinate resolution did not already match.
func ResolveProductCriteria(criteria, observedVersion string, asOf time.Time) (supplychainmodel.EOLRisk, bool) {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	spec, ok := cpe.ParseCPE23(criteria)
	if !ok {
		return supplychainmodel.EOLRisk{}, false
	}
	ver := cleanVersion(observedVersion)
	if ver == "" && spec.Version != "" && spec.Version != "*" && spec.Version != "-" {
		ver = cleanVersion(spec.Version)
	}
	if framework := mapCPEToFramework(spec.Vendor, spec.Product); framework != "" {
		if risk, matched := FromAnswer(eol.ResolveFramework(framework, ver, asOf)); matched {
			return risk, true
		}
	}
	if vendor := mapCPEToJavaVendor(spec.Vendor, spec.Product); vendor != "" || spec.Product == "jdk" || spec.Product == "jre" || spec.Product == "java_se" || spec.Product == "openjdk" || spec.Product == "corretto" {
		if risk, matched := FromAnswer(eol.ResolveProduct("java", vendor, ver, asOf)); matched {
			return risk, true
		}
	}
	return supplychainmodel.EOLRisk{}, false
}

// AttachProvenanceMetadata populates non-empty EOL/host/confidence metadata onto
// a copy-or-mutated provenance map so typed findings persist them safely.
func AttachProvenanceMetadata(prov map[string]any, meta FindingMetadata) map[string]any {
	if meta.EOLRisk == nil && meta.SubjectKind == "" && meta.SubjectID == "" && meta.HostInstanceID == "" && meta.MatchConfidenceTier == "" {
		return prov
	}
	if prov == nil {
		prov = make(map[string]any)
	}
	if meta.SubjectKind != "" {
		prov["subject_kind"] = meta.SubjectKind
	}
	if meta.SubjectID != "" {
		prov["subject_id"] = meta.SubjectID
	}
	if meta.HostInstanceID != "" {
		prov["host_instance_id"] = meta.HostInstanceID
	}
	if meta.MatchConfidenceTier != "" {
		prov["match_confidence_tier"] = meta.MatchConfidenceTier
	}
	if meta.EOLRisk != nil && meta.EOLRisk.Status != "" {
		eolMap := map[string]any{
			"status": meta.EOLRisk.Status,
		}
		if meta.EOLRisk.Cycle != "" {
			eolMap["cycle"] = meta.EOLRisk.Cycle
		}
		if meta.EOLRisk.EOLDate != "" {
			eolMap["eol_date"] = meta.EOLRisk.EOLDate
		}
		if meta.EOLRisk.SupportDate != "" {
			eolMap["support_date"] = meta.EOLRisk.SupportDate
		}
		if meta.EOLRisk.MaintenanceStatus != "" {
			eolMap["maintenance_status"] = meta.EOLRisk.MaintenanceStatus
		}
		if meta.EOLRisk.Product != "" {
			eolMap["product"] = meta.EOLRisk.Product
		}
		if meta.EOLRisk.Vendor != "" {
			eolMap["vendor"] = meta.EOLRisk.Vendor
		}
		if meta.EOLRisk.Reason != "" {
			eolMap["reason"] = meta.EOLRisk.Reason
		}
		if meta.EOLRisk.SnapshotDate != "" {
			eolMap["snapshot_date"] = meta.EOLRisk.SnapshotDate
		}
		if meta.EOLRisk.SnapshotAgeDays > 0 {
			eolMap["snapshot_age_days"] = meta.EOLRisk.SnapshotAgeDays
		}
		if meta.EOLRisk.Stale {
			eolMap["stale"] = meta.EOLRisk.Stale
		}
		prov["eol_risk"] = eolMap
	}
	return prov
}

func cleanVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

func splitMavenName(raw string) (groupID, artifactID string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, ":") {
		parts := strings.SplitN(trimmed, ":", 3)
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), parts[0] != "" && parts[1] != ""
	}
	if strings.Contains(trimmed, "/") && !strings.HasPrefix(trimmed, "pkg:") {
		parts := strings.SplitN(trimmed, "/", 2)
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), parts[0] != "" && parts[1] != ""
	}
	return "", "", false
}

func splitMavenPURL(purl string) (groupID, artifactID, version string, ok bool) {
	trimmed := strings.TrimSpace(purl)
	if !strings.HasPrefix(trimmed, "pkg:maven/") {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(trimmed, "pkg:maven/")
	if idx := strings.IndexAny(rest, "?#"); idx >= 0 {
		rest = rest[:idx]
	}
	if idx := strings.Index(rest, "@"); idx >= 0 {
		version = rest[idx+1:]
		rest = rest[:idx]
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], version, true
}

func mapNameToFramework(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case norm == "apache-tomcat" || norm == "tomcat" || strings.HasPrefix(norm, "tomcat-") ||
		strings.HasPrefix(norm, "tomcat7") || strings.HasPrefix(norm, "tomcat8") ||
		strings.HasPrefix(norm, "tomcat9") || strings.HasPrefix(norm, "tomcat10") ||
		strings.HasPrefix(norm, "tomcat11"):
		return "tomcat"
	case norm == "jboss-seam" || norm == "seam" || strings.HasPrefix(norm, "jboss-seam-"):
		return "seam"
	case norm == "struts" || norm == "struts2" || strings.HasPrefix(norm, "struts2-") || strings.HasPrefix(norm, "struts-"):
		return "struts"
	case norm == "shindig" || strings.HasPrefix(norm, "shindig-"):
		return "shindig"
	case norm == "jetty" || strings.HasPrefix(norm, "jetty-"):
		return "jetty"
	case norm == "wildfly" || strings.HasPrefix(norm, "wildfly-"):
		return "wildfly"
	case norm == "jboss-as" || strings.HasPrefix(norm, "jboss-as-"):
		return "jboss-as"
	case norm == "spring-framework" || strings.HasPrefix(norm, "spring-core") || strings.HasPrefix(norm, "spring-webmvc"):
		return "spring-framework"
	case norm == "spring-boot" || strings.HasPrefix(norm, "spring-boot-"):
		return "spring-boot"
	default:
		return ""
	}
}

func inferFrameworkVersion(rawName, observed string) string {
	if observed != "" {
		return observed
	}
	norm := strings.ToLower(strings.TrimSpace(rawName))
	for _, prefix := range []string{"tomcat", "struts"} {
		if strings.HasPrefix(norm, prefix) && len(norm) > len(prefix) {
			suffix := strings.TrimPrefix(norm, prefix)
			if _, err := strconv.Atoi(suffix); err == nil {
				return suffix
			}
		}
	}
	return ""
}

func normalizeHostJava(rawName, version string) (vendor, javaVer string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(rawName))
	if !strings.Contains(norm, "java") &&
		!strings.Contains(norm, "corretto") &&
		!strings.Contains(norm, "temurin") &&
		!strings.Contains(norm, "openjdk") &&
		!strings.HasPrefix(norm, "jdk") {
		return "", "", false
	}
	switch {
	case strings.Contains(norm, "corretto"):
		vendor = "corretto"
	case strings.Contains(norm, "temurin"):
		vendor = "temurin"
	case strings.Contains(norm, "openjdk"):
		vendor = "openjdk"
	case strings.Contains(norm, "oracle"):
		vendor = "oracle"
	}
	javaVer = version
	if javaVer == "" {
		for _, tok := range strings.FieldsFunc(norm, func(r rune) bool { return r == '-' || r == '_' }) {
			if _, err := strconv.Atoi(tok); err == nil {
				javaVer = tok
				break
			}
		}
	}
	if spec, valid := eol.NormalizeJava("java", vendor, javaVer); valid {
		return spec.Vendor, strconv.Itoa(spec.Major), true
	}
	if javaVer != "" {
		return vendor, javaVer, true
	}
	return "", "", false
}

func mapCPEToFramework(vendor, product string) string {
	v := strings.ToLower(strings.TrimSpace(vendor))
	p := strings.ToLower(strings.TrimSpace(product))
	switch {
	case v == "apache" && p == "tomcat":
		return "tomcat"
	case v == "apache" && p == "struts":
		return "struts"
	case v == "apache" && p == "shindig":
		return "shindig"
	case (v == "redhat" || v == "jboss") && (p == "jboss_seam" || p == "seam"):
		return "seam"
	case v == "eclipse" && p == "jetty":
		return "jetty"
	case v == "redhat" && p == "wildfly":
		return "wildfly"
	case (v == "redhat" || v == "jboss") && p == "jboss_application_server":
		return "jboss-as"
	case p == "spring_framework":
		return "spring-framework"
	case p == "spring_boot":
		return "spring-boot"
	default:
		return ""
	}
}

func mapCPEToJavaVendor(vendor, product string) string {
	v := strings.ToLower(strings.TrimSpace(vendor))
	p := strings.ToLower(strings.TrimSpace(product))
	switch {
	case v == "amazon" && p == "corretto":
		return "corretto"
	case p == "temurin":
		return "temurin"
	case p == "openjdk":
		return "openjdk"
	case v == "oracle" && (p == "jdk" || p == "jre" || p == "java_se"):
		return "oracle"
	default:
		return ""
	}
}
