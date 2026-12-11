// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

// CloudTFStateRawAttrSQL returns the raw tfstate identity attribute
// expression: arn, then self_link, then id, each blank-trimmed. Alias is a
// fact_records alias such as "f" or "st_fact" (no trailing dot).
func CloudTFStateRawAttrSQL(alias string) string {
	attr := alias + ".payload->'attributes'"
	return "COALESCE(NULLIF(btrim(" + attr + "->>'arn'), ''), NULLIF(btrim(" + attr + "->>'self_link'), ''), NULLIF(btrim(" + attr + "->>'id'), ''))"
}

// CloudTFStateNormalizedGCPSQL normalizes GCP https URLs to the
// //service.googleapis.com/path form owners carry.
func CloudTFStateNormalizedGCPSQL(alias string) string {
	raw := CloudTFStateRawAttrSQL(alias)
	return `regexp_replace(
    regexp_replace(` + raw + `, '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'),
    '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'
  )`
}

// CloudTFStateIdentitySQL returns the multi-cloud tfstate identity
// expression: Azure /subscriptions/ paths case-folded, else the GCP URL
// normalization. Used by the tfstate_mc leg.
func CloudTFStateIdentitySQL(alias string) string {
	raw := CloudTFStateRawAttrSQL(alias)
	return "CASE WHEN lower(" + raw + ") LIKE '/subscriptions/%' THEN lower(" + raw + ") ELSE " + CloudTFStateNormalizedGCPSQL(alias) + " END"
}

// CloudTFStateScanKeySQL returns the group-path tfstate scan key: Azure
// case-fold, GCP https URL normalization, else the raw attribute. Used by
// the tfstate_scan leg and the legacy group-path CTEs.
func CloudTFStateScanKeySQL(alias string) string {
	raw := CloudTFStateRawAttrSQL(alias)
	return `CASE WHEN ` + raw + ` IS NULL THEN NULL
  WHEN lower(` + raw + `) LIKE '/subscriptions/%' THEN lower(` + raw + `)
  WHEN ` + raw + ` LIKE 'https://www.googleapis.com/%' THEN regexp_replace(` + raw + `, '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2')
  WHEN ` + raw + ` LIKE 'https://%.googleapis.com/%' THEN regexp_replace(` + raw + `, '^https://([a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2')
  ELSE ` + raw + ` END`
}

// CloudTFStateMultiCloudPredicateSQL reports whether the tfstate raw
// attribute is an Azure or normalized-GCP identity (the tfstate_mc gate).
func CloudTFStateMultiCloudPredicateSQL(alias string) string {
	raw := CloudTFStateRawAttrSQL(alias)
	return "(lower(" + raw + ") LIKE '/subscriptions/%' OR " + CloudTFStateNormalizedGCPSQL(alias) + " LIKE '//%')"
}

// CloudTFStateConfigRepoSQL returns the precomputed tfstate config-repo
// grant value: config_repo_id, else repo_id, else empty (byte-exact with the
// legacy stateAuth third arm).
func CloudTFStateConfigRepoSQL(tablePrefix string) string {
	return "COALESCE(NULLIF(BTRIM(" + tablePrefix + "payload->>'config_repo_id'), ''), NULLIF(BTRIM(" + tablePrefix + "payload->>'repo_id'), ''), '')"
}
