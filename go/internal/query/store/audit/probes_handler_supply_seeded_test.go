// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// storeProbedCorrections are the stores each capability gained when its
// handler was probed and its tools replayed (#11807). Its store probes never
// ran the handler, so none of these reads was audited before:
//   - graph on the supply chain routes: a repository name misses the content
//     catalog and supply/chain/repository_selector.go resolves it in the graph
//     (selector.ResolveExact);
//   - graph on the secrets and IAM posture summary: the GrantPosture port reads
//     the GRANTS_ACCESS_TO edges for the summary's grant section;
//   - read_table:collector_instances on the security alert reconciliation
//     routes: the SecurityAlertCollectionState port reads the enabled
//     security_alert collector configurations for the coverage truth;
//   - content_search on the CI/CD run correlation list: its evidence summary
//     reads the static workflow artifacts from content_files.
var storeProbedCorrections = map[string][]string{
	"supply_chain.advisory_evidence.list":                   {audit.StoreGraph},
	"supply_chain.container_image_identities.aggregate":     {audit.StoreGraph},
	"supply_chain.container_image_identities.list":          {audit.StoreGraph},
	"supply_chain.impact_explanation.read":                  {audit.StoreGraph},
	"supply_chain.impact_findings.aggregate":                {audit.StoreGraph},
	"supply_chain.impact_findings.list":                     {audit.StoreGraph},
	"supply_chain.sbom_attestation_attachments.aggregate":   {audit.StoreGraph},
	"supply_chain.sbom_attestation_attachments.list":        {audit.StoreGraph},
	"supply_chain.security_alert_reconciliations.aggregate": {audit.StoreGraph, "read_table:collector_instances"},
	"supply_chain.security_alert_reconciliations.list":      {audit.StoreGraph, "read_table:collector_instances"},
	"secrets_iam.posture_summary.read":                      {audit.StoreGraph},
	"ci_cd.run_correlations.list":                           {audit.StoreContentSearch},
}

// TestAuditCatchesTheStoreProbedHandlerDeclarations is the seeded RED/GREEN
// pair for storeProbedCorrections. RED: each capability under its declaration
// before #11807 (the matrix minus the stores it gained) fails its handler
// probes on every gained store. GREEN: it passes under the matrix.
func TestAuditCatchesTheStoreProbedHandlerDeclarations(t *testing.T) {
	declared := declaredStores(t)
	used := map[string]audit.Used{}
	for _, r := range registeredProbeRuns() {
		if _, ok := storeProbedCorrections[r.probe.capability]; !ok {
			continue
		}
		used[r.probe.capability] = audit.Union(used[r.probe.capability], r.used)
	}
	for _, capability := range sortedKeys(storeProbedCorrections) {
		gained := storeProbedCorrections[capability]
		if len(used[capability].Stores) == 0 {
			t.Errorf("no handler probe of %s reads a store", capability)
			continue
		}
		old := slices.DeleteFunc(slices.Clone(declared[capability]), func(s string) bool { return slices.Contains(gained, s) })
		if len(old) != len(declared[capability])-len(gained) {
			t.Errorf("%s: the matrix %v does not declare every gained store %v", capability, declared[capability], gained)
		}
		violations := audit.UndeclaredFor(capability, old, used[capability])
		for _, store := range gained {
			if !slices.ContainsFunc(violations, func(v audit.Violation) bool { return v.Store == store }) {
				t.Errorf("RED: %s under its pre-#11807 declaration %v did not fail on %s; got %v", capability, old, store, violations)
			}
		}
		if got := audit.UndeclaredFor(capability, declared[capability], used[capability]); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}
