// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dns serves GET /api/v0/cloud/dns-records, the bounded,
// filterable, keyset-paginated active-generation readback over the
// dns_records_current read model populated by DomainDNSRecordMaterialization.
//
// The handler enforces runtime profile gating (unsupported_capability on
// local_lightweight), strict scoped-grant isolation (returning an empty page
// with TruthBasisNoBackendRead and zero database reads when access grants are
// empty), bounded limits (default 50, max 200), closed provider validation,
// opaque keyset cursor validation, and fixed-body 5xx server failure envelopes
// without leaking backend error text.
package dns
