// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cpe provides deterministic, anti-collision matching between NVD CPE 2.3
// affected-product records and Maven coordinates or EC2/SSM host applications.
//
// Every match classifies its confidence tier explicitly:
//   - "cpe_exact": exact curated GAV-to-CPE or unambiguous reverse-DNS
//     vendor+product match with version bounds satisfied.
//   - "cpe_mapped": deterministic curated ecosystem or host-package alias
//     mapping (such as AWS SSM host RPM/deb package names or legacy Maven
//     relocations).
//
// Ambiguous product-only collisions and contradicting vendor names are
// strictly rejected so unrelated packages or hosts never receive false CVEs.
package cpe
