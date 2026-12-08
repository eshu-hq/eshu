// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lifecycle

import (
	"testing"
	"time"
)

func TestResolveMavenAndHostLifecycleSignals(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		ecosystem       string
		nameOrCoord     string
		version         string
		wantPresent     bool
		wantStatus      string
		wantMaintenance string
		wantProduct     string
	}{
		{
			name:            "jboss seam maven retired eol unmaintained",
			ecosystem:       "maven",
			nameOrCoord:     "org.jboss.seam:jboss-seam",
			version:         "2.3.1.Final",
			wantPresent:     true,
			wantStatus:      "eol",
			wantMaintenance: "unmaintained",
			wantProduct:     "seam",
		},
		{
			name:        "apache shindig maven retired eol",
			ecosystem:   "maven",
			nameOrCoord: "org.apache.shindig:shindig-server",
			version:     "2.5.2",
			wantPresent: true,
			wantStatus:  "eol",
			wantProduct: "shindig",
		},
		{
			name:        "apache struts 2.3 maven eol",
			ecosystem:   "maven",
			nameOrCoord: "org.apache.struts:struts2-core",
			version:     "2.3.30",
			wantPresent: true,
			wantStatus:  "eol",
			wantProduct: "struts",
		},
		{
			name:        "apache-tomcat 8.5 host package eol",
			ecosystem:   "ssm",
			nameOrCoord: "apache-tomcat",
			version:     "8.5.50",
			wantPresent: true,
			wantStatus:  "eol",
			wantProduct: "tomcat",
		},
		{
			name:        "java 1.8.0_292 host package eol or supported check",
			ecosystem:   "ssm",
			nameOrCoord: "java-1.8.0-openjdk",
			version:     "1.8.0_292",
			wantPresent: true,
			wantProduct: "java",
		},
		{
			name:        "java-11-amazon-corretto resolved with vendor",
			ecosystem:   "ssm",
			nameOrCoord: "java-11-amazon-corretto",
			version:     "11.0.20.8.1",
			wantPresent: true,
			wantProduct: "java",
		},
		{
			name:        "unversioned tomcat10 host package fails closed across 10.0 and 10.1",
			ecosystem:   "ssm",
			nameOrCoord: "tomcat10",
			version:     "",
			wantPresent: false,
		},
		{
			name:        "unversioned tomcat9 host package resolves unique 9.0 cycle",
			ecosystem:   "ssm",
			nameOrCoord: "tomcat9",
			version:     "",
			wantPresent: true,
			wantProduct: "tomcat",
		},
		{
			name:        "unknown unrelated custom package returns false",
			ecosystem:   "maven",
			nameOrCoord: "com.acme:proprietary-widget",
			version:     "1.0.0",
			wantPresent: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ResolveArtifact(tc.ecosystem, tc.nameOrCoord, "", tc.version, asOf)
			if ok != tc.wantPresent {
				t.Fatalf("ResolveArtifact ok = %v, want %v (got=%+v)", ok, tc.wantPresent, got)
			}
			if !tc.wantPresent {
				return
			}
			if tc.wantStatus != "" && got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if tc.wantMaintenance != "" && got.MaintenanceStatus != tc.wantMaintenance {
				t.Errorf("MaintenanceStatus = %q, want %q", got.MaintenanceStatus, tc.wantMaintenance)
			}
			if tc.wantProduct != "" && got.Product != tc.wantProduct {
				t.Errorf("Product = %q, want %q", got.Product, tc.wantProduct)
			}
			if got.Reason == "" {
				t.Errorf("Reason is empty, want non-empty explanation")
			}
			if tc.nameOrCoord == "tomcat9" && got.Cycle != "9.0" {
				t.Errorf("tomcat9 Cycle = %q, want 9.0", got.Cycle)
			}
		})
	}
}
