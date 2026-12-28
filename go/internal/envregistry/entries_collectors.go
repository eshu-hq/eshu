// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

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

	// The CI/CD run collector moved to its extracted satellite
	// (eshu-hq/eshu-collector-cicd-run) with eshu-hq/eshu#13257: no in-tree
	// binary reads its framework variables anymore, so this registry carries no
	// entries for collector-cicd-run. The satellite runs through the
	// component-extension host.
	// The OCI-registry, package-registry, and security-alerts collectors moved
	// to their extracted satellites with eshu-hq/eshu#10620: no in-tree binary
	// reads their framework or target variables anymore, so this registry
	// carries no entries for those subsystems. The satellites read their own
	// activation config through the component-extension host.

	// The document-import and media-import collectors moved to their
	// extracted satellites (eshu-hq/eshu-collector-document-import and
	// eshu-hq/eshu-collector-media-import): no in-tree binary reads their
	// one-shot drain variables anymore, so this registry carries no entries
	// for those subsystems. The satellites read their own configuration
	// through the component-extension host.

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
