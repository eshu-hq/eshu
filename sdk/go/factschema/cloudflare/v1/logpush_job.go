// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// LogpushJob is the schema-version-1 payload for the "cloudflare_logpush_job"
// fact kind. It captures destination routing metadata and delivery posture only;
// raw log payloads and destination credentials are never emitted.
type LogpushJob struct {
	// AccountID is the Cloudflare account identifier that owns this Logpush job.
	AccountID string `json:"account_id"`
	// JobID is the Cloudflare Logpush job identifier (serialized as a string).
	JobID string `json:"job_id"`
	// Dataset is the Cloudflare log dataset name (for example "http_requests",
	// "firewall_events").
	Dataset string `json:"dataset"`
	// Enabled reports whether the Logpush job is currently active.
	Enabled bool `json:"enabled"`
	// DestinationScheme is the sanitized destination transport or storage scheme
	// (for example "s3", "gcs", "r2", "https", "datadog").
	DestinationScheme string `json:"destination_scheme"`

	// ZoneID is the optional zone identifier for zone-scoped Logpush jobs.
	ZoneID *string `json:"zone_id,omitempty"`
	// ZoneName is the optional canonical domain name for zone-scoped jobs.
	ZoneName *string `json:"zone_name,omitempty"`
	// Name is the optional operator-assigned Logpush job name.
	Name *string `json:"name,omitempty"`
	// DestinationHost is the sanitized destination endpoint hostname without
	// query parameters or embedded credentials.
	DestinationHost *string `json:"destination_host,omitempty"`
	// DestinationBucket is the optional cloud storage bucket name parsed from
	// the destination configuration.
	DestinationBucket *string `json:"destination_bucket,omitempty"`
	// DestinationPathPrefix is the optional sanitized storage path prefix.
	DestinationPathPrefix *string `json:"destination_path_prefix,omitempty"`
	// DestinationFingerprint is an opaque hash of the canonicalized destination
	// target, allowing drift tracking without storing credentialed URIs.
	DestinationFingerprint *string `json:"destination_fingerprint,omitempty"`
	// Frequency is the optional Logpush delivery cadence (for example "high", "low").
	Frequency *string `json:"frequency,omitempty"`
	// Kind is the optional Cloudflare Logpush job kind (for example "edge", "instant-logs").
	Kind *string `json:"kind,omitempty"`
	// LastCompleteAt is the optional RFC3339 timestamp of the last successful push.
	LastCompleteAt *string `json:"last_complete_at,omitempty"`
	// LastErrorAt is the optional RFC3339 timestamp of the most recent push error.
	LastErrorAt *string `json:"last_error_at,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this Logpush job to zones, buckets, or observability pipelines.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
