// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"testing"
	"time"
)

// frameworkNow is a fixed query clock after the curated Tomcat 8.5 and
// Struts 2.5 EOL days and before the Tomcat 9.0 and Laravel 12 EOL days, so
// status assertions never depend on the wall clock.
func frameworkNow() time.Time {
	return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
}

func TestResolveFrameworkTomcatEOL(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		major, minor int
		want         string
	}{
		{7, 0, StatusEOL},
		{8, 5, StatusEOL},
		{9, 0, StatusSupported},
		{10, 1, StatusSupported},
	} {
		ans := ResolveFrameworkEOL("tomcat", tc.major, tc.minor, true, frameworkNow())
		if ans.Status != tc.want {
			t.Errorf("tomcat %d.%d = %q, want %q", tc.major, tc.minor, ans.Status, tc.want)
		}
	}
}

func TestResolveFrameworkStrutsEOL(t *testing.T) {
	t.Parallel()

	eol := ResolveFrameworkEOL("struts", 2, 5, true, frameworkNow())
	if eol.Status != StatusEOL {
		t.Errorf("struts 2.5 = %q, want %q", eol.Status, StatusEOL)
	}
	supported := ResolveFrameworkEOL("apache-struts", 6, 0, false, frameworkNow())
	if supported.Status != StatusSupported {
		t.Errorf("apache-struts 6 = %q, want %q", supported.Status, StatusSupported)
	}
}

func TestResolveFrameworkSeamIsEOL(t *testing.T) {
	t.Parallel()

	ans := ResolveFrameworkEOL("jboss-seam", 2, 3, true, frameworkNow())
	if ans.Status != StatusEOL {
		t.Fatalf("jboss-seam 2.3 = %q, want %q", ans.Status, StatusEOL)
	}
	if ans.EOLDate == "" {
		t.Fatal("jboss-seam 2.3 carries no EOL date; an EOL signal without a date is not explainable")
	}
}

func TestResolveFrameworkLaravelAndSymfony(t *testing.T) {
	t.Parallel()

	if ans := ResolveFrameworkEOL("laravel", 10, 0, false, frameworkNow()); ans.Status != StatusEOL {
		t.Errorf("laravel 10 = %q, want %q", ans.Status, StatusEOL)
	}
	if ans := ResolveFrameworkEOL("laravel", 12, 0, false, frameworkNow()); ans.Status != StatusSupported {
		t.Errorf("laravel 12 = %q, want %q", ans.Status, StatusSupported)
	}
	if ans := ResolveFrameworkEOL("symfony", 7, 0, true, frameworkNow()); ans.Status != StatusEOL {
		t.Errorf("symfony 7.0 = %q, want %q", ans.Status, StatusEOL)
	}
	if ans := ResolveFrameworkEOL("symfony", 7, 4, true, frameworkNow()); ans.Status != StatusSupported {
		t.Errorf("symfony 7.4 = %q, want %q", ans.Status, StatusSupported)
	}
}

func TestResolveFrameworkUnknownIsUnknown(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"", "express", "django", "tomcat7-extra"} {
		ans := ResolveFrameworkEOL(name, 7, 0, true, frameworkNow())
		if ans.Status != StatusUnknown {
			t.Errorf("%q = %q, want %q", name, ans.Status, StatusUnknown)
		}
	}
	if ans := ResolveFrameworkEOL("tomcat", 99, 0, false, frameworkNow()); ans.Status != StatusUnknown {
		t.Errorf("tomcat 99 = %q, want %q", ans.Status, StatusUnknown)
	}
}

func TestResolveJavaEOL(t *testing.T) {
	t.Parallel()

	// Oracle public updates for Java 7 and 8 ended before the query clock.
	if ans := ResolveJavaEOL("oracle", 7, frameworkNow()); ans.Status != StatusEOL {
		t.Errorf("oracle java 7 = %q, want %q", ans.Status, StatusEOL)
	}
	if ans := ResolveJavaEOL("oracle", 8, frameworkNow()); ans.Status != StatusEOL {
		t.Errorf("oracle java 8 = %q, want %q", ans.Status, StatusEOL)
	}
	// Adoptium Temurin and Corretto still maintain Java 8 and 11.
	if ans := ResolveJavaEOL("temurin", 8, frameworkNow()); ans.Status != StatusSupported {
		t.Errorf("temurin java 8 = %q, want %q", ans.Status, StatusSupported)
	}
	if ans := ResolveJavaEOL("corretto", 11, frameworkNow()); ans.Status != StatusSupported {
		t.Errorf("corretto java 11 = %q, want %q", ans.Status, StatusSupported)
	}
	// Vendor lines dead everywhere stay EOL; lines whose vendor varies by
	// build stay unknown instead of guessing.
	if ans := ResolveJavaEOL("temurin", 6, frameworkNow()); ans.Status != StatusEOL {
		t.Errorf("temurin java 6 = %q, want %q", ans.Status, StatusEOL)
	}
	if ans := ResolveJavaEOL("unknown-build", 8, frameworkNow()); ans.Status != StatusUnknown {
		t.Errorf("unknown build java 8 = %q, want %q", ans.Status, StatusUnknown)
	}
	// A fallback to another vendor's table must cite the table it resolved:
	// temurin 6 reports oracle's dates, so it names java (oracle), never
	// java (temurin) alongside oracle's provenance.
	if ans := ResolveJavaEOL("temurin", 6, frameworkNow()); ans.Framework != "java (oracle)" || ans.Source != "endoflife.date/oracle-jdk" {
		t.Errorf("temurin java 6 = framework %q source %q, want java (oracle) from endoflife.date/oracle-jdk", ans.Framework, ans.Source)
	}
	// An unmapped build at a dead major resolves the oracle table too, so it
	// carries the oracle framework name rather than the bare "java".
	if ans := ResolveJavaEOL("unknown-build", 7, frameworkNow()); ans.Status != StatusEOL || ans.Framework != "java (oracle)" || ans.Source != "endoflife.date/oracle-jdk" {
		t.Errorf("unknown build java 7 = status %q framework %q source %q, want eol java (oracle) from endoflife.date/oracle-jdk", ans.Status, ans.Framework, ans.Source)
	}
	// Mapped builds that resolve their own table keep the caller's build in
	// the framework name with the matching source.
	if ans := ResolveJavaEOL("corretto", 11, frameworkNow()); ans.Framework != "java (corretto)" || ans.Source != "endoflife.date/amazon-corretto" {
		t.Errorf("corretto java 11 = framework %q source %q, want java (corretto) from endoflife.date/amazon-corretto", ans.Framework, ans.Source)
	}
}
