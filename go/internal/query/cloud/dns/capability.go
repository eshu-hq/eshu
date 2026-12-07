// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// Capability is the capability id served by GET /api/v0/cloud/dns-records.
const Capability = "cloud_dns.records.list"

// Support returns the capability support contract for cloud DNS record
// readback: unsupported on local_lightweight (which does not materialize
// dns_records_current) and derived on authoritative/full-stack/production.
func Support() querycontract.CapabilitySupport {
	localAuthoritativeMax := querycontract.TruthLevelDerived
	localFullStackMax := querycontract.TruthLevelDerived
	productionMax := querycontract.TruthLevelDerived
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &localAuthoritativeMax,
		LocalFullStackMax:     &localFullStackMax,
		ProductionMax:         &productionMax,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}
