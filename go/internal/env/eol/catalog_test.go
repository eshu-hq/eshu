// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"testing"
	"time"
)

func TestResolveFrameworkCatalog(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		product     string
		version     string
		wantStatus  string
		wantMaint   string
		wantProduct string
		wantCycle   string
		wantEOLDate string
	}{
		{
			name:        "tomcat 7 bare major EOL",
			product:     "tomcat",
			version:     "7",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "tomcat",
			wantCycle:   "7.0",
			wantEOLDate: "2021-03-31",
		},
		{
			name:        "tomcat 8.5.99 EOL",
			product:     "apache-tomcat",
			version:     "8.5.99",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "tomcat",
			wantCycle:   "8.5",
			wantEOLDate: "2024-03-31",
		},
		{
			name:        "tomcat 9 active",
			product:     "tomcat",
			version:     "9",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "tomcat",
			wantCycle:   "9.0",
			wantEOLDate: "2027-03-31",
		},
		{
			name:        "tomcat 10.1 active rolling",
			product:     "tomcat",
			version:     "10.1.30",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "tomcat",
			wantCycle:   "10.1",
		},
		{
			name:        "tomcat 8 bare major ambiguous",
			product:     "tomcat",
			version:     "8",
			wantStatus:  StatusUnknown,
			wantMaint:   MaintenanceUnknown,
			wantProduct: "tomcat",
		},
		{
			name:        "jboss seam 2.3.1.Final unmaintained",
			product:     "jboss-seam",
			version:     "2.3.1.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "seam",
			wantCycle:   "2",
			wantEOLDate: "2013-07-31",
		},
		{
			name:        "seam 3.1 unmaintained",
			product:     "seam",
			version:     "3.1.0.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "seam",
			wantCycle:   "3",
			wantEOLDate: "2012-12-31",
		},
		{
			name:        "struts 1.3.10 unmaintained",
			product:     "struts",
			version:     "1.3.10",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "struts",
			wantCycle:   "1",
			wantEOLDate: "2013-04-05",
		},
		{
			name:        "struts 2.3.37 EOL",
			product:     "apache-struts",
			version:     "2.3.37",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "struts",
			wantCycle:   "2.3",
			wantEOLDate: "2019-09-12",
		},
		{
			name:        "struts 6.7.0 active",
			product:     "struts",
			version:     "6.7.0",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "struts",
			wantCycle:   "6",
		},
		{
			name:        "shindig 2.5.2 apache attic unmaintained",
			product:     "shindig",
			version:     "2.5.2",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "shindig",
			wantCycle:   "2",
			wantEOLDate: "2015-11-18",
		},
		{
			name:        "spring-framework 5.3.39 EOL",
			product:     "spring-framework",
			version:     "5.3.39",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "spring-framework",
			wantCycle:   "5.3",
			wantEOLDate: "2024-08-31",
		},
		{
			name:        "spring-boot 2.7.18 EOL",
			product:     "spring-boot",
			version:     "2.7.18",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "spring-boot",
			wantCycle:   "2.7",
			wantEOLDate: "2023-11-24",
		},
		{
			name:        "jetty 9.4.53 EOL",
			product:     "jetty",
			version:     "9.4.53.v20231009",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "jetty",
			wantCycle:   "9",
			wantEOLDate: "2022-06-01",
		},
		{
			name:        "jetty 12.0.14 active",
			product:     "jetty",
			version:     "12.0.14",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "jetty",
			wantCycle:   "12",
		},
		{
			name:        "jboss-as 7.1.1.Final unmaintained",
			product:     "jboss-as",
			version:     "7.1.1.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "jboss-as",
			wantCycle:   "7",
			wantEOLDate: "2013-05-31",
		},
		{
			name:       "unmapped framework",
			product:    "unknown-web-framework",
			version:    "1.0.0",
			wantStatus: StatusUnknown,
			wantMaint:  MaintenanceUnknown,
		},
		{
			name:        "malformed property expression",
			product:     "tomcat",
			version:     "${tomcat.version}",
			wantStatus:  StatusUnknown,
			wantMaint:   MaintenanceUnknown,
			wantProduct: "tomcat",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ans := ResolveFramework(tc.product, tc.version, asOf)
			if ans.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q (ans=%+v)", ans.Status, tc.wantStatus, ans)
			}
			if ans.MaintenanceStatus != tc.wantMaint {
				t.Fatalf("MaintenanceStatus = %q, want %q", ans.MaintenanceStatus, tc.wantMaint)
			}
			if ans.Product != tc.wantProduct {
				t.Fatalf("Product = %q, want %q", ans.Product, tc.wantProduct)
			}
			if ans.Cycle != tc.wantCycle {
				t.Fatalf("Cycle = %q, want %q", ans.Cycle, tc.wantCycle)
			}
			if ans.EOLDate != tc.wantEOLDate {
				t.Fatalf("EOLDate = %q, want %q", ans.EOLDate, tc.wantEOLDate)
			}
			if ans.Reason == "" {
				t.Fatal("Reason must be non-empty")
			}
		})
	}
}

func TestResolveMavenCoordinate(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		groupID     string
		artifactID  string
		version     string
		wantStatus  string
		wantMaint   string
		wantProduct string
		wantCycle   string
	}{
		{
			name:        "jboss seam core",
			groupID:     "org.jboss.seam",
			artifactID:  "jboss-seam",
			version:     "2.3.1.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "seam",
			wantCycle:   "2",
		},
		{
			name:        "jboss seam sub-group",
			groupID:     "org.jboss.seam.faces",
			artifactID:  "seam-faces",
			version:     "3.1.0.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "seam",
			wantCycle:   "3",
		},
		{
			name:        "apache struts2-core",
			groupID:     "org.apache.struts",
			artifactID:  "struts2-core",
			version:     "2.5.33",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "struts",
			wantCycle:   "2.5",
		},
		{
			name:        "apache struts 6",
			groupID:     "org.apache.struts",
			artifactID:  "struts2-core",
			version:     "6.7.0",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "struts",
			wantCycle:   "6",
		},
		{
			name:        "apache shindig-server",
			groupID:     "org.apache.shindig",
			artifactID:  "shindig-server",
			version:     "2.5.2",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "shindig",
			wantCycle:   "2",
		},
		{
			name:        "apache tomcat-catalina",
			groupID:     "org.apache.tomcat",
			artifactID:  "tomcat-catalina",
			version:     "8.5.99",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "tomcat",
			wantCycle:   "8.5",
		},
		{
			name:        "apache tomcat embed core",
			groupID:     "org.apache.tomcat.embed",
			artifactID:  "tomcat-embed-core",
			version:     "10.1.30",
			wantStatus:  StatusSupported,
			wantMaint:   MaintenanceActive,
			wantProduct: "tomcat",
			wantCycle:   "10.1",
		},
		{
			name:        "spring framework core",
			groupID:     "org.springframework",
			artifactID:  "spring-core",
			version:     "5.3.39",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "spring-framework",
			wantCycle:   "5.3",
		},
		{
			name:        "spring boot starter",
			groupID:     "org.springframework.boot",
			artifactID:  "spring-boot-starter-web",
			version:     "2.7.18",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "spring-boot",
			wantCycle:   "2.7",
		},
		{
			name:        "eclipse jetty server",
			groupID:     "org.eclipse.jetty",
			artifactID:  "jetty-server",
			version:     "9.4.53.v20231009",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantProduct: "jetty",
			wantCycle:   "9",
		},
		{
			name:        "jboss as server",
			groupID:     "org.jboss.as",
			artifactID:  "jboss-as-server",
			version:     "7.1.1.Final",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceUnmaintained,
			wantProduct: "jboss-as",
			wantCycle:   "7",
		},
		{
			name:       "unmapped maven coordinate",
			groupID:    "com.example",
			artifactID: "custom-lib",
			version:    "1.2.3",
			wantStatus: StatusUnknown,
			wantMaint:  MaintenanceUnknown,
		},
		{
			name:       "missing artifactID",
			groupID:    "org.apache.tomcat",
			artifactID: "",
			version:    "8.5.99",
			wantStatus: StatusUnknown,
			wantMaint:  MaintenanceUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ans := ResolveMavenCoordinate(tc.groupID, tc.artifactID, tc.version, asOf)
			if ans.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q (ans=%+v)", ans.Status, tc.wantStatus, ans)
			}
			if ans.MaintenanceStatus != tc.wantMaint {
				t.Fatalf("MaintenanceStatus = %q, want %q", ans.MaintenanceStatus, tc.wantMaint)
			}
			if ans.Product != tc.wantProduct {
				t.Fatalf("Product = %q, want %q", ans.Product, tc.wantProduct)
			}
			if ans.Cycle != tc.wantCycle {
				t.Fatalf("Cycle = %q, want %q", ans.Cycle, tc.wantCycle)
			}
		})
	}
}

func TestResolveSignatureHandlesTomcatInEmbeddedSnapshot(t *testing.T) {
	t.Parallel()
	sn, err := LoadSnapshot()
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	ans := Resolve(sn, "tomcat", 8, 5, true, asOf)
	if ans.Status != StatusEOL || ans.Cycle != "8.5" || ans.EOLDate != "2024-03-31" || ans.Product != "tomcat" {
		t.Fatalf("Resolve(tomcat 8.5) = %+v", ans)
	}

	missing := Resolve(sn, "tomcat", 99, 0, true, asOf)
	if missing.Status != StatusUnknown || missing.Product != "tomcat" {
		t.Fatalf("Resolve(tomcat 99.0) = %+v, want unknown", missing)
	}
}

func TestResolveProductRuntimesAndFrameworks(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Standard endoflife.date runtimes through ResolveProduct.
	if ans := ResolveProduct("node", "", "22.1.0", asOf); ans.Status != StatusSupportEnding || ans.MaintenanceStatus != MaintenanceSecurityOnly || ans.Product != "nodejs" || ans.Cycle != "22" {
		t.Fatalf("ResolveProduct(node 22.1.0) = %+v", ans)
	}
	if ans := ResolveProduct("node", "", "20.11.0", asOf); ans.Status != StatusEOL || ans.Product != "nodejs" || ans.Cycle != "20" {
		t.Fatalf("ResolveProduct(node 20.11.0) = %+v", ans)
	}
	if ans := ResolveProduct("go", "", "v1.24.3", asOf); ans.Product != "go" || ans.Cycle != "1.24" {
		t.Fatalf("ResolveProduct(go v1.24.3) = %+v", ans)
	}
	if ans := ResolveProduct("node", "", ">=20", asOf); ans.Status != StatusUnknown || ans.Product != "nodejs" {
		t.Fatalf("ResolveProduct(node >=20) = %+v, want unknown", ans)
	}

	// Curated frameworks through ResolveProduct.
	if ans := ResolveProduct("tomcat", "", "8.5.100", asOf); ans.Status != StatusEOL || ans.Product != "tomcat" {
		t.Fatalf("ResolveProduct(tomcat 8.5.100) = %+v", ans)
	}
	if ans := ResolveProduct("wildfly", "", "26.1.3.Final", asOf); ans.Status != StatusEOL || ans.Product != "wildfly" {
		t.Fatalf("ResolveProduct(wildfly 26.1.3.Final) = %+v", ans)
	}

	// Unknown product.
	if ans := ResolveProduct("nonexistent-runtime", "", "1.0.0", asOf); ans.Status != StatusUnknown || ans.Product != "" {
		t.Fatalf("ResolveProduct(nonexistent) = %+v, want unknown", ans)
	}
}

func TestResolveVersionWithFixtureSnapshot(t *testing.T) {
	t.Parallel()
	sn := mustParse(t)
	ans := ResolveVersion(sn, "node", "20.11.0", fixtureNow())
	if ans.Status != StatusEOL || ans.Cycle != "20" || ans.EOLDate != "2026-04-30" {
		t.Fatalf("ResolveVersion(node 20.11.0) = %+v", ans)
	}
}

func TestParseMajorMinorEdgeCases(t *testing.T) {
	t.Parallel()
	valid := []struct {
		in       string
		maj, min int
		hasMin   bool
	}{
		{"v22.1.0", 22, 1, true},
		{"6-SNAPSHOT", 6, 0, false},
		{"7+build1", 7, 0, false},
		{"9.4.53.v20231009", 9, 4, true},
	}
	for _, tc := range valid {
		maj, minVal, hasMin, ok := parseMajorMinor(tc.in)
		if !ok || maj != tc.maj || minVal != tc.min || hasMin != tc.hasMin {
			t.Fatalf("parseMajorMinor(%q) = (%d,%d,%v,%v), want (%d,%d,%v,true)",
				tc.in, maj, minVal, hasMin, ok, tc.maj, tc.min, tc.hasMin)
		}
	}
	invalid := []string{"", "latest", "2-3", "7+", "8.x", "8.5.x", "8.5abc", "8abc", "2..3", ">=8.5"}
	for _, in := range invalid {
		if _, _, _, ok := parseMajorMinor(in); ok {
			t.Fatalf("parseMajorMinor(%q) succeeded, want false", in)
		}
	}
}

func TestParseCatalogValidationAndLegacyMavenRules(t *testing.T) {
	t.Parallel()
	if _, err := parseCatalog([]byte(`not-json`)); err == nil {
		t.Fatal("parseCatalog must reject invalid JSON")
	}
	if _, err := parseCatalog([]byte(`{"frameworks":[{"slug":""}]}`)); err == nil {
		t.Fatal("parseCatalog must reject empty framework slug")
	}

	var nilCat *catalogData
	if _, ok := nilCat.lookupFramework("tomcat"); ok {
		t.Fatal("nil catalog must not match framework")
	}
	if _, ok := nilCat.lookupMaven("org.apache.tomcat", "tomcat-catalina"); ok {
		t.Fatal("nil catalog must not match maven coordinate")
	}

	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if ans := ResolveMavenCoordinate("struts", "struts", "1.3.10", asOf); ans.Status != StatusEOL || ans.Product != "struts" {
		t.Fatalf("legacy struts:struts = %+v", ans)
	}
	if ans := ResolveMavenCoordinate("tomcat", "catalina", "6.0.53", asOf); ans.Status != StatusEOL || ans.Product != "tomcat" {
		t.Fatalf("legacy tomcat:catalina = %+v", ans)
	}
	if ans := ResolveMavenCoordinate("org.wildfly.core", "wildfly-core", "26.0.0.Final", asOf); ans.Status != StatusEOL || ans.Product != "wildfly" {
		t.Fatalf("org.wildfly.core = %+v", ans)
	}
}
