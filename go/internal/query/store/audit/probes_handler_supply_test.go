// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	supplyRoot = "/api/v0/supply-chain/"
	cicdRoot   = "/api/v0/ci-cd/run-correlations"
	iamRoot    = "/api/v0/secrets-iam/"
	iacRoot    = "/api/v0/iac/"
	// probeAccount is a valid 12-digit AWS account id; the IaC management
	// routes refuse the router's "<account_id>" stand-in before any read, so
	// the handler probes carry the shape that reaches the store.
	probeAccount = "123456789012"
	probeARN     = "arn:aws:ec2:us-east-1:123456789012:instance/i-1"
)

// supplyChainHandlerProbes drives every supply chain read route through the
// production-wired handler (#11807). The store probes (probes()) drive the
// store branches with canned rows; these drive the handler, so the reads the
// handler makes before and around its store call (the repository selector,
// readiness, collector state) are audited. Each probe runs with the winners
// read gate off and on, and every probe that names repository:r gets a
// name-selector variant (nameSelectorProbes), the shape that resolves the
// repository in the graph.
//
// The gate-on state answers supports readiness false (the EXISTS default), so
// a supports route refuses with 503 there; runProbe's Found rerun answers it
// true. The third state, winnersReadyState, also seeds a fresh winners
// watermark, so a gate-on route reaches the read behind the watermark check.
func supplyChainHandlerProbes() []handlerProbe {
	route := func(capability, variant, target string) []handlerProbe {
		var out []handlerProbe
		for _, winners := range []bool{false, true} {
			out = append(out, handlerProbe{capability, variant + winnersGateSuffix(winners), func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				return serve(ctx, wiredSupplyChainHandler(sql, graph, winners), target, "")
			}})
		}
		return append(out, handlerProbe{capability, variant + winnersReadyState, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			sql.Rows = freshWatermark
			return serve(ctx, wiredSupplyChainHandler(sql, graph, true), target, "")
		}})
	}
	const repo = "repository_id=" + canonicalProbeRepo
	var out []handlerProbe
	for _, r := range []struct{ capability, variant, target string }{
		{"supply_chain.sbom_attestation_attachments.list", "repository", supplyRoot + "sbom-attestations/attachments?limit=10&" + repo},
		{"supply_chain.sbom_attestation_attachments.list", "subject digest", supplyRoot + "sbom-attestations/attachments?limit=10&subject_digest=sha256:abc"},
		{"supply_chain.sbom_attestation_attachments.aggregate", "count", supplyRoot + "sbom-attestations/attachments/count?" + repo},
		{"supply_chain.sbom_attestation_attachments.aggregate", "inventory", supplyRoot + "sbom-attestations/attachments/inventory?group_by=attachment_status&limit=10&" + repo},
		{"supply_chain.advisory_catalog.list", "catalog", supplyRoot + "advisories?limit=10"},
		{"supply_chain.advisory_evidence.list", "repository", supplyRoot + "advisories/evidence?limit=10&" + repo},
		{"supply_chain.advisory_evidence.list", "cve", supplyRoot + "advisories/evidence?limit=10&cve_id=CVE-1"},
		{"supply_chain.advisory_evidence.list", "vulnerability detail", supplyRoot + "vulnerabilities/CVE-1"},
		{"supply_chain.impact_findings.list", "repository", supplyRoot + "impact/findings?limit=10&" + repo},
		{"supply_chain.impact_findings.list", "cve", supplyRoot + "impact/findings?limit=10&cve_id=CVE-1"},
		{"supply_chain.impact_findings.aggregate", "count", supplyRoot + "impact/findings/count?" + repo},
		{"supply_chain.impact_findings.aggregate", "inventory", supplyRoot + "impact/inventory?group_by=severity&limit=10&" + repo},
		{"supply_chain.impact_explanation.read", "explain", supplyRoot + "impact/explain?cve_id=CVE-1&" + repo},
		{"supply_chain.impact_explanation.read", "explain finding", supplyRoot + "impact/explain?finding_id=f1"},
		{"supply_chain.impact_explanation.read", "packet", "/api/v0/investigations/supply-chain/impact/packet?cve_id=CVE-1&" + repo},
		// The container image routes resolve source_repository_id through the
		// repository selector; repository_id is a plain image repository filter.
		{"supply_chain.container_image_identities.list", "source repository", supplyRoot + "container-images/identities?limit=10&source_" + repo},
		{"supply_chain.container_image_identities.list", "digest", supplyRoot + "container-images/identities?limit=10&digest=sha256:abc"},
		{"supply_chain.container_image_identities.aggregate", "count", supplyRoot + "container-images/identities/count?source_" + repo},
		{"supply_chain.container_image_identities.aggregate", "inventory", supplyRoot + "container-images/identities/inventory?group_by=outcome&limit=10&source_" + repo},
		{"supply_chain.security_alert_reconciliations.list", "repository", supplyRoot + "security-alerts/reconciliations?limit=10&" + repo},
		{"supply_chain.security_alert_reconciliations.aggregate", "count", supplyRoot + "security-alerts/reconciliations/count?" + repo},
		{"supply_chain.security_alert_reconciliations.aggregate", "inventory", supplyRoot + "security-alerts/reconciliations/inventory?group_by=provider&limit=10&" + repo},
	} {
		out = append(out, route(r.capability, r.variant, r.target)...)
	}
	return out
}

// winnersReadyState names the supply chain ready state in a probe variant:
// the winners read gate on and a fresh winners watermark.
const winnersReadyState = ", winners on, fresh watermark"

// freshWatermark answers the winners watermark read with a fresh timestamp and
// leaves every other statement to the Recorder's class answer.
func freshWatermark(query string) db.Rows {
	if query == impact.SelectWinnersWatermarkQuery {
		return audit.StaticRows([]any{time.Now().UTC()})
	}
	return nil
}

// recordedWatermark reports whether rec recorded the winners watermark read.
func recordedWatermark(rec *audit.Recorder) bool {
	return slices.ContainsFunc(rec.Statements(), func(s audit.Statement) bool {
		return s.SQL == impact.SelectWinnersWatermarkQuery
	})
}

// getHandlerProbe is a handler probe that sends one GET to target through the
// handler build wires on the probe's recorders.
func getHandlerProbe(capability, variant, target string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
	return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return serve(ctx, build(sql, graph), target, "")
	}}
}

// cicdHandlerProbes drives the CI/CD run correlation routes through the
// production-wired handler (#11807).
func cicdHandlerProbes() []handlerProbe {
	mount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter { return wiredCICDHandler(sql) }
	mountRM := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
		return wiredSupplyChainReadModelHandler(sql)
	}
	const repo = "repository_id=" + canonicalProbeRepo
	return []handlerProbe{
		getHandlerProbe("ci_cd.run_correlations.list", "repository", cicdRoot+"?limit=10&"+repo, mount),
		getHandlerProbe("ci_cd.run_correlations.aggregate", "count", cicdRoot+"/count?"+repo, mount),
		getHandlerProbe("ci_cd.run_correlations.aggregate", "inventory", cicdRoot+"/inventory?group_by=outcome&limit=10&"+repo, mount),
		getHandlerProbe("ci_cd.runs.list", "repository", "/api/v0/ci-cd/runs?limit=10&"+repo, mount),
		getHandlerProbe("ci_cd.deployments.list", "repository", "/api/v0/ci-cd/deployments?limit=10&"+repo, mount),
		getHandlerProbe("supply_chain.sbom_components.list", "repository", "/api/v0/supply-chain/sbom-components?limit=10&"+repo, mountRM),
		getHandlerProbe("supply_chain.code_scanning_alerts.list", "repository", "/api/v0/supply-chain/code-scanning/alerts?limit=10&"+repo, mountRM),
		getHandlerProbe("supply_chain.secret_scanning_alerts.list", "repository", "/api/v0/supply-chain/secret-scanning/alerts?limit=10&"+repo, mountRM),
	}
}

// secretsIAMHandlerProbes drives the secrets and IAM posture routes through
// the production-wired handler (#11807).
func secretsIAMHandlerProbes() []handlerProbe {
	mount := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredSecretsIAMHandler(sql, graph)
	}
	mountWorkItem := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
		return wiredWorkItemHandler(sql)
	}
	const scope = "scope_id=scope:r"
	return []handlerProbe{
		getHandlerProbe("secrets_iam.identity_trust_chains.list", "scope", iamRoot+"identity-trust-chains?limit=10&"+scope, mount),
		getHandlerProbe("secrets_iam.privilege_posture_observations.list", "scope", iamRoot+"privilege-posture-observations?limit=10&"+scope, mount),
		getHandlerProbe("secrets_iam.secret_access_paths.list", "scope", iamRoot+"secret-access-paths?limit=10&"+scope, mount),
		getHandlerProbe("secrets_iam.posture_gaps.list", "scope", iamRoot+"posture-gaps?limit=10&"+scope, mount),
		getHandlerProbe("secrets_iam.posture_summary.read", "scope", iamRoot+"posture-summary?"+scope, mount),
		getHandlerProbe("vault.inventory.list", "scope", "/api/v0/vault/inventory?limit=10&"+scope, mount),
		getHandlerProbe("work_items.list", "project", "/api/v0/work-items?limit=10&project_key=PLAT", mountWorkItem),
		getHandlerProbe("work_items.detail", "key", "/api/v0/work-items/PLAT-1", mountWorkItem),
	}
}

// iacManagementHandlerProbes drives the IaC management routes through the
// production-wired handler (#11807).
func iacManagementHandlerProbes() []handlerProbe {
	post := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredIaCHandler(sql, graph), target, body)
		}}
	}
	exact := `{"account_id":"` + probeAccount + `","arn":"` + probeARN + `"}`
	account := `{"account_id":"` + probeAccount + `","limit":10}`
	return []handlerProbe{
		post("iac_management.find_unmanaged_resources", "account", iacRoot+"unmanaged-resources", account),
		post("iac_management.get_status", "exact arn", iacRoot+"management-status", exact),
		post("iac_management.explain_status", "exact arn", iacRoot+"management-status/explain", exact),
		post("iac_management.propose_terraform_import_plan", "account", iacRoot+"terraform-import-plan/candidates", account),
	}
}

// exemptRouteDrive is how exemptRouteProblems drives one exempt route: the
// production-wired builder of the handler that serves it, in the shape a
// no-store probe takes, and the request targets that reach each branch.
type exemptRouteDrive struct {
	build   func(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) mounter
	targets []string
}

// exemptRouteTargets lists, per routeCoverageExemptions route, its handler
// builder and the request targets that drive each of its handler branches.
var exemptRouteTargets = map[string]exemptRouteDrive{
	// The scanner contract answers the whole contract, one route's slice of it,
	// or a 400 for an unknown route name.
	scannerContractRoute: {build: supplyChainBuild, targets: []string{
		supplyRoot + "vulnerability-scanner/contract",
		supplyRoot + "vulnerability-scanner/contract?route=impact_count",
		supplyRoot + "vulnerability-scanner/contract?route=whole_graph",
	}},
}

// TestExemptRoutesReadNothing backs every routeCoverageExemptions entry with
// exemptRouteProblems on the real tree.
func TestExemptRoutesReadNothing(t *testing.T) {
	for _, problem := range exemptRouteProblems(routeCoverageExemptions, exemptRouteTargets) {
		t.Error(problem)
	}
}

// TestExemptRouteGuardCatchesAReadingRoute is the seeded RED/GREEN pair for
// exemptRouteProblems. GREEN: the real exemptions read nothing. RED: an
// exemption planted on the impact findings count route, which reads its
// aggregate store, fails on its reads; an exempt route with no targets fails.
func TestExemptRouteGuardCatchesAReadingRoute(t *testing.T) {
	if got := exemptRouteProblems(routeCoverageExemptions, exemptRouteTargets); len(got) != 0 {
		t.Fatalf("GREEN: the real exemptions fail: %v", got)
	}
	const capability, route = "supply_chain.impact_findings.aggregate", "GET /api/v0/supply-chain/impact/findings/count"
	exempt := map[string]map[string]string{capability: {route: "planted"}}
	targets := map[string]exemptRouteDrive{route: {build: supplyChainBuild, targets: []string{
		supplyRoot + "impact/findings/count?repository_id=" + canonicalProbeRepo,
	}}}
	problems := exemptRouteProblems(exempt, targets)
	want := capability + ": exempt route " + route + " issued "
	if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED: a planted exemption on a reading route: want a problem starting %q, got %v", want, problems)
	}
	if slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, " matched ") }) {
		t.Errorf("RED: the planted target should match its route; got %v", problems)
	}
	want = capability + ": exempt route " + route + " has no exemptRouteTargets entry"
	if got := exemptRouteProblems(exempt, nil); !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, want) }) {
		t.Errorf("RED: an exempt route without targets: want %q, got %v", want, got)
	}
}

// exemptRouteProblems drives each branch of every exempt route (targets)
// through its production-wired handler in every state a no-store probe runs
// (noReadVariants: both wiring states, the graph empty and answering hitRow,
// and an unscoped caller and each scoped grant). It reports a route with no
// targets, a target that does not match its route, and any read: an exempt
// route that starts reading a store fails, so the exemption cannot hide a read.
func exemptRouteProblems(exempt map[string]map[string]string, targets map[string]exemptRouteDrive) []string {
	var problems []string
	for _, capability := range sortedKeys(exempt) {
		for _, route := range sortedKeys(exempt[capability]) {
			drive := targets[route]
			if len(drive.targets) == 0 {
				problems = append(problems, fmt.Sprintf("%s: exempt route %s has no exemptRouteTargets entry", capability, route))
			}
			for _, target := range drive.targets {
				mismatched := false
				probe := noStoreProbe{capability: capability, variant: target, target: target, build: drive.build}
				for _, v := range noReadVariants(probe) {
					sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
					var routes []string
					v.run(context.WithValue(context.Background(), routeRecorderKey{}, &routes), sql, graph)
					if (len(routes) != 1 || routes[0] != route) && !mismatched {
						mismatched = true
						problems = append(problems, fmt.Sprintf("%s: target %s matched %v, want %s", capability, target, routes, route))
					}
					if reads := len(sql.Statements()) + len(graph.Reads()); reads != 0 {
						problems = append(problems, fmt.Sprintf("%s: exempt route %s issued %d reads for %s (%s); probe it instead",
							capability, route, reads, target, v.variant))
					}
				}
			}
		}
	}
	return problems
}
