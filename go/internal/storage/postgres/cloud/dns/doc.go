// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dns implements the Postgres read and write store for
// materialized multi-cloud DNS records (dns_records_current, migration 448),
// canonical-node phase-gated sibling-scope lookups (LoadActiveAccountResources
// and ListAccountSiblingScopes) used by DomainDNSRecordMaterialization, and
// bounded readback for GET /api/v0/cloud/dns-records.
package dns
