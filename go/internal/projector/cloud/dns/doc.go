// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dns builds the reducer intent trigger for multi-cloud DNS record
// materialization (DomainDNSRecordMaterialization) whenever a scope generation
// carries aws_dns_record, gcp_dns_record, azure_dns_record,
// cloudflare_dns_record, or cloud DNS zone resource facts (including
// cloudflare_zone).
package dns
