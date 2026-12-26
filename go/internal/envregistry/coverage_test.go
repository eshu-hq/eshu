// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
)

// coreScanFiles are the config files whose ESHU_* reads must all be declared in
// the registry. This is the CI coverage gate: it keeps the registry from
// drifting away from the code it documents. Container-registry credential
// variables (ESHU_*_OCI_*, ESHU_*_PACKAGE_*) are integration-test gating read
// only from _test.go and are intentionally out of scope.
var coreScanFiles = []string{
	"internal/runtime/data_stores.go",
	"internal/runtime/config.go",
	"internal/runtime/postgres/config.go",
	"internal/runtime/postgres/snapshot_export_qualification.go",
	"internal/runtime/pprof.go",
	"internal/content/config_artifact_derive.go",
	"cmd/reducer/code_value_flow_stale_cleanup_config.go",
	"cmd/reducer/infra_inventory_reconcile_wiring.go",
	"cmd/reducer/generation_retention_wiring.go",
	"cmd/reducer/supply_chain_impact_asset_dirty_trigger_consumer.go",
	"cmd/reducer/producer_activation_wiring.go",
	"cmd/reducer/relationship_backstop_wiring.go",
	"cmd/reducer/delegated_admin_wiring.go",
	"internal/collector/claim/store/select.go",
	"cmd/collector-component-extension/config.go",
	"cmd/ingester/files_group_probe.go",
	"internal/collector/githost/pinned_refs.go",
	"internal/collector/repo/git/selection_pinned_refs.go",
	"internal/storage/postgres/wake/channels.go",
	"internal/component/provenance.go",
	"internal/content/writer_config.go",
	"internal/storage/postgres/content_writer_batch.go",
	"internal/storage/postgres/backfill/pool.go",
	"cmd/webhook-intake/config.go",
	"internal/collector/githost/webhook_handoff_config.go",
	"internal/collector/githost/workers_sharding.go",
	"internal/collector/repo/git/webhook_trigger_handoff_config.go",
	"internal/collector/repo/git/selection_sharding.go",
	"cmd/bootstrap-data-plane/main.go",
	"cmd/bootstrap-data-plane/schema_adoption.go",
	"cmd/bootstrap-index/bootstrap_collector_commit.go",
	"cmd/bootstrap-index/bootstrap_pipeline.go",
	"cmd/bootstrap-index/graph_schema.go",
	"cmd/bootstrap-index/main.go",
	"cmd/bootstrap-index/nornicdb_wiring.go",
	"cmd/bootstrap-index/nornicdb_entity_phase_concurrency.go",
	"cmd/bootstrap-index/wiring.go",
	"cmd/eshu/client.go",
	"cmd/eshu/root.go",
	"cmd/projector/nornicdb_wiring.go",
	"cmd/reducer/config.go",
	"cmd/reducer/config_projection.go",
	"cmd/reducer/endpoint_presence_wiring.go",
	"cmd/reducer/provenance_gauge_wiring.go",
	"cmd/reducer/secrets_iam_graph_wiring.go",
	"internal/cli/graphinstall/source.go",
	"internal/cli/localsupervisor/graph_process.go",
	"internal/cli/localsupervisor/graph_settings.go",
	"internal/cli/localsupervisor/host_settings.go",
	"internal/cli/localsupervisor/mcpbridge.go",
	"internal/collector/githost/backpressure.go",
	"internal/collector/githost/config.go",
	"internal/collector/githost/deadline/deadline.go",
	"internal/collector/githost/options.go",
	"internal/collector/githost/reconcile_config.go",
	"internal/collector/githost/resolve/env.go",
	"internal/collector/gitsatellite/contract.go",
	// Legacy in-tree collector files retained until Wave 3A-2b deletes them.
	"internal/collector/repo/git/discovery_env.go",
	"internal/collector/repo/git/selection_config.go",
	"internal/collector/repo/git/selection_workers.go",
	"internal/collector/repo/git/snapshot_parser_options.go",
	"internal/reducer/intents/shared/worker/config.go",
}

var esuVarPattern = regexp.MustCompile(`ESHU_[A-Z0-9_]+`)

func TestRegistryCoversCoreEnvCallSites(t *testing.T) {
	t.Parallel()
	r := Default()
	goRoot := goModuleRoot(t)

	uncovered := map[string][]string{}
	for _, rel := range coreScanFiles {
		path := filepath.Join(goRoot, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		seen := map[string]struct{}{}
		for _, name := range esuVarPattern.FindAllString(string(data), -1) {
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			if !r.Covers(name) {
				uncovered[name] = append(uncovered[name], rel)
			}
		}
	}

	if len(uncovered) > 0 {
		names := make([]string, 0, len(uncovered))
		for name := range uncovered {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			t.Errorf("%s is read in %v but not declared in the envregistry; add it to coreEntries", name, uncovered[name])
		}
	}
}

func TestRegistryRetiresDeadNornicDBScaleLiveVar(t *testing.T) {
	t.Parallel()
	if Default().Covers("ESHU_CLOUD_RESOURCE_BACKFILL_NORNICDB_SCALE_LIVE") {
		t.Fatal("ESHU_CLOUD_RESOURCE_BACKFILL_NORNICDB_SCALE_LIVE is retired and must not be registered")
	}
}

// goModuleRoot returns the directory containing go.mod by walking up from the
// test's working directory (the package directory).
func goModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate go.mod above the test working directory")
		}
		dir = parent
	}
}
