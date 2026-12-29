// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package eol joins declared runtimes, Java vendor builds, and curated
// framework or servlet-container versions against vendored endoflife.date
// snapshots and embedded lifecycle catalogs, so a read path can answer
// whether a runtime or dependency is supported without network access
// (issues #9163, #12310; research in #8820).
//
// The embedded snapshots directory holds one endoflife.date per-product JSON
// file for each mapped runtime (including java.json) plus a snapshot_date
// file with the UTC day of the fetch. The embedded frameworks/frameworks.json
// file holds Java vendor-specific lifecycle overrides (corretto, temurin,
// openjdk, oracle) and curated framework and servlet-container lifecycles
// (Tomcat, JBoss Seam, Apache Struts, Apache Shindig, Spring Framework,
// Spring Boot, Jetty, JBoss AS, WildFly) with Maven coordinate mappings.
//
// Resolve, ResolveDefault, ResolveVersion, ResolveProduct, ResolveFramework,
// and ResolveMavenCoordinate report supported, eol, support-ending, or unknown
// along with EOLDate, SupportDate, MaintenanceStatus, Product, Vendor, Reason,
// snapshot date, snapshot age in days, and staleness; DefaultSnapshot logs
// any embedded load failure once via log/slog and surfaces an explicit unknown
// answer naming the load error. Companion ResolveFrameworkEOL and ResolveJavaEOL
// (framework.go) resolve additional framework and Java vendor-build entries
// to FrameworkAnswer. Missing or ambiguous data is never read as supported:
// an unmapped product, a missing cycle, a bare ambiguous major, or an
// unparseable version string all yield StatusUnknown.
package eol
