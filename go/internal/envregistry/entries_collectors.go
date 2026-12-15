// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

// collectorFrameworkEntries returns the five standard hosted-collector framework
// variables for one collector. The lease/poll/heartbeat names are passed
// explicitly because collectors are inconsistent about the "_COLLECTOR_" infix;
// the registry records the exact names each collector reads. Defaults match
// internal/workflow/defaults.go (lease 60s, heartbeat 20s) and the common 1s
// poll interval; pass a non-empty pollDefault to override the common 1s default.
func collectorFrameworkEntries(subsystem, instanceID, ownerID, pollInterval, pollDefault, leaseTTL, heartbeat string) []Entry {
	if pollDefault == "" {
		pollDefault = "1s"
	}
	entries := make([]Entry, 0, 5)
	if instanceID != "" {
		entries = append(entries, Entry{Name: instanceID, Type: VarString, Subsystem: subsystem, Description: "Instance ID selecting this collector instance from ESHU_COLLECTOR_INSTANCES_JSON."})
	}
	if ownerID != "" {
		entries = append(entries, Entry{Name: ownerID, Type: VarString, Subsystem: subsystem, Description: "Lease owner identifier; defaults to the hostname."})
	}
	if pollInterval != "" {
		entries = append(entries, Entry{Name: pollInterval, Type: VarDuration, Default: pollDefault, Subsystem: subsystem, Description: "Poll interval for discovering targets."})
	}
	if leaseTTL != "" {
		entries = append(entries, Entry{Name: leaseTTL, Type: VarDuration, Default: "60s", Subsystem: subsystem, Description: "Workflow claim lease TTL."})
	}
	if heartbeat != "" {
		entries = append(entries, Entry{Name: heartbeat, Type: VarDuration, Default: "20s", Subsystem: subsystem, Description: "Claim heartbeat interval; must be less than the lease TTL."})
	}
	return entries
}

// collectorEntries declares the hosted-collector production configuration
// variables. ESHU_COMPONENT_* and ESHU_COLLECTOR_INSTANCES_JSON are intentionally
// absent here because they are already declared in coreEntries (component and
// coordinator subsystems) and are reused by the component-extension collector.
// Container-registry credential variables (ESHU_*_OCI_*, ESHU_*_PACKAGE_*) are
// integration-test gating read only from _test.go and are out of scope.
var collectorEntries = func() []Entry {
	var entries []Entry
	add := func(es ...Entry) { entries = append(entries, es...) }

	// The Grafana and Prometheus-Mimir collectors moved to their extracted
	// satellites with eshu-hq/eshu#10619: no in-tree binary reads their
	// framework or target variables anymore, so this registry carries no
	// entries for those subsystems. The satellites read their own
	// activation config through the component-extension host.

	// Collectors whose poll/lease/heartbeat omit the "_COLLECTOR_" infix.
	add(collectorFrameworkEntries("collector-cicd-run",
		"ESHU_CICD_RUN_COLLECTOR_INSTANCE_ID", "ESHU_CICD_RUN_COLLECTOR_OWNER_ID",
		"ESHU_CICD_RUN_POLL_INTERVAL", "", "ESHU_CICD_RUN_CLAIM_LEASE_TTL", "ESHU_CICD_RUN_HEARTBEAT_INTERVAL")...)
	// The OCI-registry, package-registry, and security-alerts collectors moved
	// to their extracted satellites with eshu-hq/eshu#10620: no in-tree binary
	// reads their framework or target variables anymore, so this registry
	// carries no entries for those subsystems. The satellites read their own
	// activation config through the component-extension host.

	// document-import collector (#8879): disabled-by-default one-shot reviewed-image
	// OCR drain. No framework vars: no polling, no claims, no lease. Every pin is
	// required when enabled; a missing piece fails startup closed.
	add(
		Entry{Name: "ESHU_DOC_IMPORT_ENABLED", Type: VarBool, Default: "false", Subsystem: "collector-document-import", Description: "Opts in to the one-shot reviewed-image OCR drain; anything but true exits 0 with zero commits."},
		Entry{Name: "ESHU_DOC_IMPORT_TIER", Type: VarString, Subsystem: "collector-document-import", Description: "Deployment tier allowed to inject the engine; the only accepted value is qa (QA tier, #8879). Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_ARTIFACT_DIR", Type: VarString, Subsystem: "collector-document-import", Description: "Absolute directory of reviewed image files to drain. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_BINARY_PATH", Type: VarString, Subsystem: "collector-document-import", Description: "Absolute path of the pinned tesseract executable, never resolved via PATH. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_BINARY_SHA256", Type: VarString, Subsystem: "collector-document-import", Description: "Pinned hex SHA-256 of the tesseract executable. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_LIBRARIES", Type: VarString, Subsystem: "collector-document-import", Description: "Semicolon-separated path=digest pins for the tesseract shared libraries; at least one. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_TESSDATA_DIR", Type: VarString, Subsystem: "collector-document-import", Description: "Absolute tessdata directory holding eng.traineddata. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_MODEL_SHA256", Type: VarString, Subsystem: "collector-document-import", Description: "Pinned hex SHA-256 of eng.traineddata. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_TESSERACT_ENGINE_VERSION", Type: VarString, Subsystem: "collector-document-import", Description: "Reviewed tesseract release the binary must report, e.g. 5.5.0. Required when enabled."},
		Entry{Name: "ESHU_DOC_IMPORT_SCOPE_PREFIX", Type: VarString, Default: "document-import-ocr", Subsystem: "collector-document-import", Description: "Scope ID prefix for drained generations."},
		Entry{Name: "ESHU_DOC_IMPORT_SOURCE_SYSTEM", Type: VarString, Default: "document_import", Subsystem: "collector-document-import", Description: "Source system recorded on drained scopes."},
		Entry{Name: "ESHU_DOC_IMPORT_MAX_ARTIFACTS", Type: VarInt, Default: "1024", Subsystem: "collector-document-import", Description: "Per-run artifact bound; must stay positive and cannot be disabled."},
	)

	// media-import collector (#8879, #9729 AC2): disabled-by-default one-shot
	// reviewed-audio transcript drain on the QA tier only. No framework vars:
	// no polling, no claims, no lease. Every pin is required when enabled; a
	// missing piece fails startup closed.
	add(
		Entry{Name: "ESHU_MEDIA_IMPORT_ENABLED", Type: VarBool, Default: "false", Subsystem: "collector-media-import", Description: "Opts in to the one-shot reviewed-audio transcript drain; anything but true exits 0 with zero commits."},
		Entry{Name: "ESHU_MEDIA_IMPORT_TIER", Type: VarString, Subsystem: "collector-media-import", Description: "Deployment tier allowed to inject the engine; the only accepted value is qa (QA tier, #8879). Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_ARTIFACT_DIR", Type: VarString, Subsystem: "collector-media-import", Description: "Absolute directory of reviewed audio files to drain. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_WHISPER_BINARY_PATH", Type: VarString, Subsystem: "collector-media-import", Description: "Absolute path of the pinned whisper-cli executable, never resolved via PATH. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_WHISPER_BINARY_SHA256", Type: VarString, Subsystem: "collector-media-import", Description: "Pinned hex SHA-256 of the whisper-cli executable. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_WHISPER_MODEL_PATH", Type: VarString, Subsystem: "collector-media-import", Description: "Absolute path of the pinned ggml model file. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_WHISPER_MODEL_SHA256", Type: VarString, Subsystem: "collector-media-import", Description: "Pinned hex SHA-256 of the model file. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_WHISPER_ENGINE_VERSION", Type: VarString, Subsystem: "collector-media-import", Description: "Reviewed whisper.cpp release the backend records, e.g. v1.9.5. Required when enabled."},
		Entry{Name: "ESHU_MEDIA_IMPORT_SCOPE_PREFIX", Type: VarString, Default: "media-import-transcript", Subsystem: "collector-media-import", Description: "Scope ID prefix for drained generations."},
		Entry{Name: "ESHU_MEDIA_IMPORT_SOURCE_SYSTEM", Type: VarString, Default: "media_import", Subsystem: "collector-media-import", Description: "Source system recorded on drained scopes."},
		Entry{Name: "ESHU_MEDIA_IMPORT_MAX_ARTIFACTS", Type: VarInt, Default: "1024", Subsystem: "collector-media-import", Description: "Per-run artifact bound; must stay positive and cannot be disabled."},
	)

	// component-extension collector: the ESHU_COMPONENT_* policy vars are already
	// in coreEntries; only the collector-framework vars are added here, plus the
	// GitHub App credential vars the host mints installation tokens with (#9185).
	add(
		Entry{Name: "ESHU_GITHUB_APP_ID", Type: VarString, Subsystem: "collector-component-extension", Description: "GitHub App ID the component-extension host mints installation tokens with (#9185). Read once at worker startup together with ESHU_GITHUB_APP_PRIVATE_KEY and ESHU_GITHUB_APP_INSTALLATIONS; any of the three empty keeps the static config path with no provider. Never crosses the extension stdio boundary."},
		Entry{Name: "ESHU_GITHUB_APP_INSTALLATIONS", Type: VarString, Subsystem: "collector-component-extension", Description: "JSON object mapping claimed scope IDs, or github-owner:<host>/<owner> keys for derived Go reachability scopes (#10027), to the GitHub App installation that serves them for host-minted tokens (#9185). Malformed JSON, an empty map, or blank scope/installation entries fail worker startup closed naming only the variable."},
		Entry{Name: "ESHU_GITHUB_APP_PRIVATE_KEY", Type: VarString, Subsystem: "collector-component-extension", Description: "GitHub App PEM private key the component-extension host mints installation tokens with (#9185). Single-line secret-environment bodies are re-wrapped at mint time; the key never crosses the extension stdio boundary, only the minted token does."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_INSTANCE_ID", Type: VarString, Subsystem: "collector-component-extension", Description: "Instance ID for the component-extension collector."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_OWNER_ID", Type: VarString, Subsystem: "collector-component-extension", Description: "Lease owner identifier; defaults to the hostname."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_POLL_INTERVAL", Type: VarDuration, Default: "1s", Subsystem: "collector-component-extension", Description: "Poll interval for discovering component activations."},
		// The extracted worker's own fallback is 600s, not the 60s workflow
		// default above: satellites run paced multi-minute walks and the
		// ruled NVD envelope must cover the >=546s measured walk floor
		// (eshu-hq/eshu#10446).
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL", Type: VarDuration, Default: "600s", Subsystem: "collector-component-extension", Description: "Extracted-worker claim lease TTL for heartbeat-renewed crash detection; satellite execution duration is bounded separately by ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION", Type: VarDuration, Default: "30m", Subsystem: "collector-component-extension", Description: "Hard execution-timeout ceiling for one claimed component-extension satellite run, decoupled from ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL so heartbeating scans can outlive a single lease TTL (#12854). Must be a positive Go duration; when unset, defaults to 30m (or ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL when larger). Background claim heartbeats still cancel execution immediately if the lease is lost."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_HEARTBEAT_INTERVAL", Type: VarDuration, Default: "20s", Subsystem: "collector-component-extension", Description: "Claim heartbeat interval; must be less than the lease TTL."},
		Entry{Name: "ESHU_AWS_CARRY_FORWARD_MAX_AGE", Type: VarDuration, Default: "72h", Subsystem: "collector-component-extension", Description: "How old carried AWS rows may be before the carry stops and they retract (eshu-hq/eshu#12471, eshu-hq/eshu#12540). Read only by the worker for the aws collector kind. For a transiently failed service the age is the host clock minus the oldest observed_at among the slice's carryable rows other than vulnerability posture rows, and an expired service carries none of its rows. Each posture row in a service that does carry, or in a cut Inspector2 posture read, is also aged by its own observed_at. Strictly more than this value expires, exactly this value still carries. A Go duration from 1h to 720h inclusive; anything else, including 0, a negative value, and garbage, stops aws worker startup with an error that names the variable, and no value disables the bound. Unset keeps 72h. Counted in eshu_dp_aws_carry_forward_slices_total{outcome=expired} and observed in eshu_dp_aws_carry_forward_age_seconds."},
		Entry{Name: "ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED", Type: VarBool, Default: "false", Subsystem: "collector-component-extension", Description: "Global opt-in gate for bounded, finding-anchored AWS CloudTrail LookupEvents enrichment (Arbiter Ruling 4, eshu-hq/eshu#12858). Defaults to false; BOTH this variable and per-target claim config cloudtrail_lookup.enabled must be true before LookupEvents runs. Strictly bounded to HIGH/CRITICAL non-sample GuardDuty finding actors, [first_seen-1h, last_seen+1h] capped at 24h, max 50 redacted events per anchor, max 20 anchors per (account, region) per generation, paced at 1.0 req/s (burst 1) below AWS's non-adjustable 2 TPS quota. Requires explicit opt-in IAM permission cloudtrail:LookupEvents (never in the default IAM policy); AccessDenied degrades gracefully to an aws_warning. Unset or blank stays false; any non-boolean spelling fails closed naming this variable."},
		Entry{Name: "ESHU_COMPONENT_COLLECTOR_SCOPE_KIND", Type: VarString, Subsystem: "collector-component-extension", Description: "Scope kind for component activations (e.g. organization, team)."},
		Entry{Name: "ESHU_EXTENSIONHOST_CUTOVER_ENABLED", Type: VarBool, Default: "false", Subsystem: "collector-component-extension", Description: "Default-off gate for the extension-host enabled flow (eshu-hq/eshu#8877). Unset or blank keeps the in-tree claim path; a set value must be a Go boolean spelling (strconv.ParseBool) or startup fails naming this variable. When true, the worker also requires ESHU_WORKFLOW_CLAIM_PLANE_URL and the producer pin below, routes claims through the claim-plane client, commits through the plane commit fence, keeps slot-scope run reads on core Postgres by explicit carve-out, and re-reads live grants through the cutover gate under the pinned holder identity."},
		Entry{Name: "ESHU_EXTENSIONHOST_CUTOVER_PRODUCER_ID", Type: VarString, Subsystem: "collector-component-extension", Description: "Producer ID pin for the extension-host cutover client (eshu-hq/eshu#8877). Required when ESHU_EXTENSIONHOST_CUTOVER_ENABLED is true and must equal the verified component manifest metadata.id, or startup fails naming only this variable; the refused value is never echoed."},
		Entry{Name: "ESHU_EXTENSIONHOST_CUTOVER_PRODUCER_VERSION", Type: VarString, Subsystem: "collector-component-extension", Description: "Producer version pin for the extension-host cutover client (eshu-hq/eshu#8877). Required when ESHU_EXTENSIONHOST_CUTOVER_ENABLED is true and must equal the verified component manifest metadata.version, or startup fails naming only this variable; the refused value is never echoed."},
	)

	return entries
}()
