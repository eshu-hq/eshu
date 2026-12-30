# vulnconfig

Vulnerability-intelligence policy and config surface for
`go/internal/workflow`. Storage-neutral value contracts with
`Validate` methods; no planning, scheduling, or persistence lives here.

## What lives here

- `vulnerability_intelligence_config*.go`: NVD, GHSA, and CVEList derivation
  configs plus shared derivation validation.
- `vulnerability_intelligence_ghsa_*_test.go` and parity rows: test-only
  hand-copied snapshot of the extracted
  `eshu-collector-vulnerability-intelligence` GHSA target-validation rules
  (at commit `3f28ef090c`), verifying in-tree GHSA config validation parity.
- `osv_directory_ecosystems.go`: the OSV change-feed bucket directories
  mapped onto derivation ecosystems.
- `owned_package_manager_aliases.go`, `owned_target_slot_progress.go`:
  owned-package ecosystem aliases and target-slot progress.
- `scanner_image_target.go`, `running_image_discovery.go`,
  `running_image_observation.go`: scanner and running-image target shapes.
- `security_alert_config.go`, `vulnerability_intelligence_source_cache.go`:
  security-alert and source-cache policy.
- `normalize_json.go`, `derived_target_planning_mode.go`: shared JSON
  document normalization and planning-mode validation entry points reused
  across derivation sections.

## Ownership and operation

- Owners: workflow and vulnerability-intelligence reviewers.
- Configs must stay explicit and bounded: unknown ecosystems, unlisted
  sources, and unbounded targets fail validation before the coordinator
  plans work.
- The planner consumes these types; the reducer and storage own durable
  state. Do not add planning logic or persistence here.
- Telemetry: none in this package. Validation failures surface through the
  caller's instruments.
