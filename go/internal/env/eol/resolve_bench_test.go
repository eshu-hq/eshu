// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"testing"
	"time"
)

// BenchmarkResolve measures one join: the cost a future read path pays per
// declared version. The snapshot loads once and is reused across answers.
func BenchmarkResolve(b *testing.B) {
	sn, err := LoadSnapshot()
	if err != nil {
		b.Fatalf("LoadSnapshot: %v", err)
	}
	now := time.Now().UTC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Resolve(sn, "go", 1, 24, true, now)
	}
}

// BenchmarkResolveJava measures Java vendor-build normalization and lifecycle
// resolution per call using the cached embedded snapshot.
func BenchmarkResolveJava(b *testing.B) {
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	_ = ResolveProduct("java", "", "corretto-11.0.20", asOf)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ResolveProduct("java", "", "corretto-11.0.20", asOf)
	}
}

// BenchmarkResolveFramework measures framework/servlet-container resolution
// against the cached embedded curated catalog.
func BenchmarkResolveFramework(b *testing.B) {
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	_ = ResolveFramework("tomcat", "8.5.99", asOf)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ResolveFramework("tomcat", "8.5.99", asOf)
	}
}

// BenchmarkResolveMavenCoordinate measures Maven GAV mapping and framework EOL
// resolution against the cached embedded curated catalog.
func BenchmarkResolveMavenCoordinate(b *testing.B) {
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	_ = ResolveMavenCoordinate("org.apache.struts", "struts2-core", "2.5.33", asOf)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ResolveMavenCoordinate("org.apache.struts", "struts2-core", "2.5.33", asOf)
	}
}

// BenchmarkLoadSnapshot measures parsing the embedded snapshot and curated
// catalog once at startup. The read path calls it once and reuses the Snapshot.
func BenchmarkLoadSnapshot(b *testing.B) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := LoadSnapshot(); err != nil {
			b.Fatalf("LoadSnapshot: %v", err)
		}
	}
}
