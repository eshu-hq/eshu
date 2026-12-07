// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package eol joins repository runtime declarations against a vendored
// endoflife.date snapshot, so a read path can answer whether a declared
// runtime is still supported without any network access (issue #9163,
// research in (#8820)). Framework and Java vendor-build joins
// (ResolveFrameworkEOL, ResolveJavaEOL, framework.go) answer the same
// question for servlet containers, frameworks, and Java builds from a curated
// catalog (issue #12310).
//
// The snapshot directory holds one endoflife.date per-product JSON file for
// each mapped slug plus a snapshot_date file with the UTC day of the fetch.
// The join is a pure function of the snapshot, the declared runtime and
// version, and the clock: Resolve reports supported, eol, support-ending or
// unknown, and every answer carries the snapshot date, its age in days, and
// whether the snapshot is past its refresh window. Missing data is never
// read as supported: an unmapped runtime, a missing product file, a missing
// cycle, or an unresolvable version all yield unknown.
//
// Framework, servlet-container, and Java vendor-build answers
// (ResolveFrameworkEOL, ResolveJavaEOL, framework.go) resolve against a
// curated table instead of the snapshot directory, because endoflife.date
// tracks runtimes, not frameworks. Every entry cites its endoflife.date
// product and fetch day in FrameworkAnswer.Source except JBoss Seam: no
// endoflife.date product exists for the archived project, so its entry is
// curated from the upstream archive (last release 2.3.1.Final, 2012) and
// marked unmaintained. See README.md ("Curated entries").
package eol
