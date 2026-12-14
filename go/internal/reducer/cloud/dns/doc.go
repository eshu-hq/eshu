// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dns implements DomainDNSRecordMaterialization, joining raw AWS
// Route 53, plaintext or fingerprinted GCP, fingerprinted Azure, and
// raw/redacted Cloudflare DNS records
// with active sibling cloud resource facts into dns_records_current (Postgres)
// and canonical :DNSRecord, IN_ZONE, and exact-only ROUTES_TO graph truth (Neo4j).
package dns
