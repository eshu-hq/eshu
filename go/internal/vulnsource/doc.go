// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package vulnsource defines shared vulnerability source checkpoint and
// freshness state values used by collectors, storage, status, and query
// surfaces.
//
// SourceForScopeID derives the stored source token from a vulnerability scope
// id; it is the one parser shared by the extension host's source-state
// recorder and pinned against the coordinator's and the readiness reader's
// scope grammar (#9420); of the ghsa scopes it accepts
// vuln-intel://ghsa/reviewed and vuln-intel://ghsa/malware, with the same
// optional '?' suffix as the other sources. It accepts
// vuln-intel://cve_list/cve for explicit owned CVE IDs (#9880).
// DefaultFreshnessWindow is the shared freshness window.
//
// The package also owns the coordinator-minted scope shapes a core binary must
// read without a collector. ParseDerivedOSVSlotScope, DerivedScopePackageKeys,
// and SlotScopePackageKeys read the derived OSV forms and yield the package keys
// readiness joins on; ParseEPSSFindingsSlotScope (and transition
// ParseEPSSFindingsScope) validate derived first_epss scopes (#13248, #9876);
// NVDWindowScopeID and ParseNVDWindowScope mint and read the per-window NVD
// form, with NormalizeNVDWindowTime keeping planned, sent, and stored bounds
// bit-identical. Its only Eshu dependency is packageidentity.
package vulnsource
