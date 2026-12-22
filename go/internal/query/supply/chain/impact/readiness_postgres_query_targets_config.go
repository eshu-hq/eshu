// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// readinessComponentInstanceSchema is the schema_version marker on
// collector_instances.configuration envelopes whose collector-specific config
// lives under component_config rather than at the top level (#13144).
const readinessComponentInstanceSchema = "eshu.component.instance.v1"

// readinessVulnerabilityInstanceConfigSQL evaluates the effective
// vulnerability_intelligence configuration JSONB for an active
// collector_instances row aliased as `instance`:
//   - For schema_version = 'eshu.component.instance.v1', component_config
//     replaces top-level keys (never merges and never falls back to top-level
//     keys): an object component_config is unwrapped; absent or null
//     component_config reads as '{}' (non-object non-null values fail closed
//     via readinessVulnerabilityInstanceConfigInvalidSQL).
//   - For legacy instances (absent or non-v1 schema_version), top-level
//     instance.configuration is read unchanged.
const readinessVulnerabilityInstanceConfigSQL = `(CASE
    WHEN instance.configuration->>'schema_version' = '` + readinessComponentInstanceSchema + `'
    THEN CASE
        WHEN JSONB_TYPEOF(instance.configuration->'component_config') = 'object'
        THEN instance.configuration->'component_config'
        ELSE '{}'::jsonb
    END
    ELSE instance.configuration
END)`

// readinessVulnerabilityInstanceConfigInvalidSQL fails closed as
// source_targets_malformed when an enabled v1 vulnerability_intelligence
// instance carries a present, non-null, non-object component_config (for
// example array, string, number, or boolean).
const readinessVulnerabilityInstanceConfigInvalidSQL = `(instance.configuration->>'schema_version' = '` + readinessComponentInstanceSchema + `'
    AND COALESCE(JSONB_TYPEOF(instance.configuration->'component_config'), 'null') NOT IN ('object', 'null'))`
