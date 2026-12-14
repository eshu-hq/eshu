// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/mcp"
	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// capturedToolRequest is one HTTP request the production MCP router sent for a
// matrix tool: method, request URI and body, kept so it can be sent again.
type capturedToolRequest struct {
	method, target string
	body           []byte
}

// toolReplay is what one captured tool request read when it was sent again
// through the wired handlers: the union of every replay state (no auth context
// and each scoped grant, graph empty and answering hitRow, and a second wiring
// state: the local authoritative profile for the code handler and the winners
// read gate on for the supply chain handler).
type toolReplay struct {
	capability, tool, method, pattern, target string
	body                                      string
	used                                      audit.Used
	reads                                     int
	served                                    bool
	// states lists every replay state the request ran in, in order.
	states []replayState
	// answers holds the answers the one-row guards fail on (oneRowGuarded),
	// from every state.
	answers []audit.Answer
	// statuses holds the response status of every state that served it.
	statuses []routeStatus
}

// toolReplayExemptions names, per capability, a "tool METHOD pattern" key
// whose every replayed request shape answers before any read, with the reason.
// The replay of such a route drives nothing, so without an entry it fails.
var toolReplayExemptions = map[string]map[string]string{}

// storeProbedReplayGap is why the replay skips the capabilities only a store
// probe (probes()) covers: no handler probe drives their routes, so their tool
// requests are not replayed through production wiring. The supply chain,
// CI/CD, IaC management, and secrets and IAM capabilities now have handler
// probes (probes_handler_supply_test.go) and are replayed, as are the
// documentation and freshness capabilities with handler probes. The rest (the
// admission decision, audit, drift, replatforming,
// code flow, documentation evidence packet and documentation findings,
// generation lifecycle, Kubernetes, observability and work item reads) still
// skip, so a handler-side read of theirs is not audited. The reachability
// capabilities have handler probes (probes_handler_reachability_test.go) and
// are replayed.
const storeProbedReplayGap = "store-probed only: no handler probe drives its routes, so its " +
	"production request shapes are not replayed"

// replayedCapabilities returns the capabilities the replay covers, those whose
// handler probes count as coverage (handler-probed and not partial), and the
// capabilities it leaves out with storeProbedReplayGap as the reason.
func replayedCapabilities() (map[string]bool, map[string]string) {
	covered := map[string]bool{}
	for _, p := range handlerProbes() {
		if _, partial := partialHandlerCapabilities[p.capability]; !partial {
			covered[p.capability] = true
		}
	}
	outOfScope := map[string]string{}
	for _, p := range probes() {
		if !covered[p.capability] {
			outOfScope[p.capability] = storeProbedReplayGap
		}
	}
	return covered, outOfScope
}

// toolRequestShapes dispatches tool through the production router with every
// argument map the router probes with (router.RouteProbeArguments: the
// example, the stand-in map whose repo_id is the "<repo_id>" name
// selector, and the empty map), plus each enum value and boolean of the schema
// and a non-zero integer offset set on, and each property dropped from, the
// example and stand-in maps. It
// returns every request the dispatch sent.
func toolRequestShapes(tool string, schema any) []capturedToolRequest {
	var out []capturedToolRequest
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		out = append(out, capturedToolRequest{r.Method, r.URL.RequestURI(), body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	logger := slog.New(slog.DiscardHandler)
	for _, args := range expandedToolArguments(schema) {
		_, _, _, _ = mcp.RunReadOnlyTool(context.Background(), capture, tool, args, "", logger)
	}
	return out
}

// replayOffset is the non-zero page offset the replay sets on every tool
// with an integer offset property, so a read that only a later page takes
// (a keyset or count branch) is replayed; the router's own maps send the
// schema default or minimum.
const replayOffset = 25

// expandedToolArguments is the argument set toolRequestShapes dispatches.
func expandedToolArguments(schema any) []map[string]any {
	base := router.RouteProbeArguments(schema)
	out := append([]map[string]any{}, base...)
	raw, err := json.Marshal(schema)
	if err != nil {
		return out
	}
	var parsed struct {
		Properties map[string]struct {
			Type any   `json:"type"`
			Enum []any `json:"enum"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return out
	}
	for _, seed := range base[:2] {
		for _, key := range sortedKeys(parsed.Properties) {
			prop := parsed.Properties[key]
			values := append([]any{}, prop.Enum...)
			if fmt.Sprint(prop.Type) == "boolean" {
				values = append(values, true, false)
			}
			if key == "offset" && fmt.Sprint(prop.Type) == "integer" {
				values = append(values, replayOffset) // a later page, past the placeholder offset
			}
			for _, value := range values {
				args := cloneArgs(seed, "")
				args[key] = value
				out = append(out, args)
			}
			out = append(out, cloneArgs(seed, key))
		}
	}
	return out
}

func cloneArgs(seed map[string]any, drop string) map[string]any {
	out := make(map[string]any, len(seed))
	for key, value := range seed {
		if key != drop {
			out[key] = value
		}
	}
	return out
}

// replayBuilders lists every wired handler builder, the production code
// handler first under profile, then one handler of each type the no-store
// probes build. A non-production profile is the second wiring
// state: it also turns the supply chain winners read gate on, so every supply
// chain request shape is replayed with the gate off and on, and sets the status
// handler's Governance and NarrationPosture.
func replayBuilders(sql *audit.Recorder, graph *audit.GraphRecorder, profile querycontract.QueryProfile) []mounter {
	return append([]mounter{
		wiredCodeHandler(sql, graph, profile), wiredRegistryHandler(sql, graph), wiredInfraHandler(sql, graph),
		wiredImpactHandlerProfile(sql, graph, profile), wiredCompareHandler(sql, graph), wiredRepositoryHandler(sql, graph),
		wiredSecurityHandler(sql, graph, profile),
		wiredComputePostureHandler(sql, graph, profile), wiredRemediationProgressHandler(sql, profile), wiredTrustedAdvisorHandler(sql, profile),
		wiredImageHandler(graph), wiredDependencyHandler(graph), wiredCodeownersHandler(sql, graph), wiredOwnershipHandler(sql, graph), wiredManifestDependenciesHandler(sql),
		wiredEvidenceHandler(sql, graph), wiredContentHandler(sql), wiredDeployConfigHandler(sql, graph), wiredLanguageHandler(sql, graph),
		wiredIaCHandler(sql, graph), wiredServiceCatalogHandler(sql), wiredSemanticSearchHandler(sql),
		wiredSupplyChainHandler(sql, graph, profile != ""), wiredSupplyChainReadModelHandler(sql), wiredCICDHandler(sql), wiredSecretsIAMHandler(sql, graph), wiredWorkItemHandler(sql),
		wiredStatusHandlerState(sql, graph, profile != ""),
		wiredTagHistoryHandler(graph), wiredRuntimeDeclarationHandler(graph), wiredSSMHostInventoryHandler(sql, graph),
		wiredDocumentationHandler(sql), wiredSemanticEvidenceHandler(sql), wiredCloudInventoryHandler(sql), wiredCloudDNSHandler(sql), wiredTerraformCatalogHandler(sql), wiredFreshnessHandler(sql, profile != ""),
		wiredEntityHandler(sql, graph), wiredGraphEntityInventoryHandler(graph), wiredReportHandler(sql, graph, profile != ""), wiredIncidentHandler(sql, graph),
		&obsassets.Handler{Assets: obsassets.NewPostgresAssetStoreWithReadStore(sql), Binder: obsassets.NewGraphAssetBinder(graph), Profile: profile},
		wiredAdminReindexHandler(sql, graph),
	}, noStoreReplayBuilders(sql, graph, profile != "")...)
}

// toolReplays replays every request shape of every MCP tool of every
// capability in covered. The result depends only on the tree, so it is built
// once per covered set and shared: the full replay is the package's costliest
// step (audit.Classify over the supply chain impact statements in every replay
// state). A covered set inside the replayed capabilities is read from the
// full replay: buildToolReplays replays each capability's requests on their
// own and probeReplays keys on the capability, so the full replay's entries
// of a capability, in order, are exactly that capability's own replay.
// Callers must not modify the result.
func toolReplays(t *testing.T, covered map[string]bool) []toolReplay {
	t.Helper()
	full, _ := replayedCapabilities()
	for capability := range covered {
		if !full[capability] {
			return cachedToolReplays(t, covered)
		}
	}
	all := cachedToolReplays(t, full)
	if len(covered) == len(full) {
		return all
	}
	var out []toolReplay
	for _, r := range all {
		if covered[r.capability] {
			out = append(out, r)
		}
	}
	return out
}

// cachedToolReplays is buildToolReplays cached by covered set.
func cachedToolReplays(t *testing.T, covered map[string]bool) []toolReplay {
	t.Helper()
	key := strings.Join(sortedKeys(covered), ",")
	replayCache.Lock()
	defer replayCache.Unlock()
	if cached, ok := replayCache.byCovered[key]; ok {
		return cached
	}
	out := buildToolReplays(t, covered)
	replayCache.byCovered[key] = out
	return out
}

// replayCache holds toolReplays results by covered set.
var replayCache = struct {
	sync.Mutex
	byCovered map[string][]toolReplay
}{byCovered: map[string][]toolReplay{}}

// buildToolReplays is toolReplays without the cache.
func buildToolReplays(t *testing.T, covered map[string]bool) []toolReplay {
	t.Helper()
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(repoRoot(t), "specs"))
	if err != nil {
		t.Fatalf("LoadMatrix: %v", err)
	}
	schemas := map[string]any{}
	for _, tool := range mcp.ReadOnlyTools() {
		schemas[tool.Name] = tool.InputSchema
	}
	type job struct {
		capability, tool string
		req              capturedToolRequest
	}
	var jobs []job
	for _, capability := range matrix.Capabilities {
		if !covered[capability.Capability] {
			continue
		}
		for _, tool := range capability.Tools {
			schema, ok := schemas[tool]
			if !ok {
				continue // an API surface name, not a registered MCP tool
			}
			seen := map[string]bool{}
			for _, req := range toolRequestShapes(tool, schema) {
				path, _, _ := strings.Cut(req.target, "?")
				if strings.HasSuffix(path, "/") || strings.Contains(path, "//") {
					continue // an empty path id; dispatch refuses it before the route runs
				}
				key := req.method + " " + req.target + " " + string(req.body)
				if seen[key] {
					continue
				}
				seen[key] = true
				jobs = append(jobs, job{capability.Capability, tool, req})
			}
		}
	}
	// Each replay builds its own recorders and handlers, so the requests are
	// independent; a bounded pool runs them in parallel and keeps their order.
	out := make([]toolReplay, len(jobs))
	next := make(chan int)
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				out[i] = replayToolRequest(jobs[i].capability, jobs[i].tool, jobs[i].req)
			}
		}()
	}
	for i := range jobs {
		next <- i
	}
	close(next)
	wg.Wait()
	return append(out, probeReplays(out)...)
}

// probeReplays audits, for every route a tool replay reached, the handler
// probes of any capability that drive the same route against the tool's
// capability. The router's stand-in values can fail a route's validation
// (an unsupported language, an unknown verb), so the probes' valid request
// bodies stand in for the shapes the router cannot build.
func probeReplays(replays []toolReplay) []toolReplay {
	byPattern := map[string][]probeRun{}
	for _, r := range registeredProbeRuns() {
		for _, route := range r.routes {
			byPattern[route] = append(byPattern[route], r)
		}
	}
	seen := map[string]bool{}
	var out []toolReplay
	for _, r := range replays {
		key := r.capability + " " + r.tool + " " + r.pattern
		if !r.served || seen[key] {
			continue
		}
		seen[key] = true
		for _, run := range byPattern[r.pattern] {
			out = append(out, toolReplay{
				capability: r.capability, tool: r.tool, method: r.method, pattern: r.pattern,
				target: "probe " + run.probe.capability + " / " + run.probe.variant, served: true,
				used: run.used, reads: run.reads,
			})
		}
	}
	return out
}

// toolReplayProblems is the replay rule as a pure function, so the seeded test
// can plant each failure: a replayed request that reads a store its tool's
// capability does not declare (or a read the classifier cannot attribute), any
// read of a capability that declares only status_fixed or delegated, a request
// no wired handler serves, a tool route whose every replayed shape reads
// nothing and has no exemption (a no-store capability's routes must read
// nothing and need none), a stale exemption, and an exemption on a no-store
// capability.
func toolReplayProblems(declared map[string][]string, replays []toolReplay, exempt map[string]map[string]string) []string {
	var problems []string
	readsByRoute := map[string]map[string]int{}
	for _, r := range replays {
		if !r.served {
			problems = append(problems, fmt.Sprintf("%s: tool %s sends %s %s, which no wired handler serves; add its builder to replayBuilders",
				r.capability, r.tool, r.method, r.target))
			continue
		}
		key := r.tool + " " + r.pattern
		if readsByRoute[r.capability] == nil {
			readsByRoute[r.capability] = map[string]int{}
		}
		readsByRoute[r.capability][key] += r.reads
		if token := noStoreToken(declared[r.capability]); token != "" && r.reads > 0 {
			problems = append(problems, fmt.Sprintf("%s: tool %s request %s %s %s issued %d reads but declares only %s: "+
				"%s never excuses a recorded read", r.capability, r.tool, r.method, r.target, r.body, r.reads, token, token))
		}
		for _, violation := range audit.UndeclaredFor(r.capability, declared[r.capability], r.used) {
			problems = append(problems, fmt.Sprintf("%s: tool %s request %s %s %s reads %s but declares %v",
				r.capability, r.tool, r.method, r.target, r.body, violation, declared[r.capability]))
		}
	}
	for _, capability := range sortedKeys(readsByRoute) {
		for _, key := range sortedKeys(readsByRoute[capability]) {
			if readsByRoute[capability][key] == 0 && exempt[capability][key] == "" && noStoreToken(declared[capability]) == "" {
				problems = append(problems, fmt.Sprintf("%s: every replayed shape of %s reads nothing; fix the shape or exempt it (toolReplayExemptions)",
					capability, key))
			}
		}
	}
	for _, capability := range sortedKeys(exempt) {
		for _, key := range sortedKeys(exempt[capability]) {
			if token := noStoreToken(declared[capability]); token != "" {
				problems = append(problems, fmt.Sprintf("%s: replay exemption for %s names a %s capability, "+
					"whose tool routes must read nothing anyway; drop it", capability, key, token))
				continue
			}
			if reads, ok := readsByRoute[capability][key]; !ok || reads > 0 {
				problems = append(problems, fmt.Sprintf("%s: replay exemption for %s is stale: the route reads or is not replayed", capability, key))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// shapeBlockedCapabilities replays the tools of every partial capability and
// returns those whose replay still fails against their declaration. A partial
// capability waived for a request shape (a topic body the classifier
// misreads) has every route probed; this keeps its entry from reading as
// stale while the shape still fails, and lets it go stale once the shape
// passes.
func shapeBlockedCapabilities(t *testing.T, declared map[string][]string) map[string]bool {
	t.Helper()
	partial := map[string]bool{}
	for capability := range partialHandlerCapabilities {
		partial[capability] = true
	}
	return replayBlockedCapabilities(declared, toolReplays(t, partial), toolReplayExemptions)
}

// replayGapCeiling pins the replay gap: the store-probed capabilities with no
// handler probe, whose tool request shapes the replay does not audit. The list
// may only shrink: a new handler probe fails the ceiling until it is lowered
// to match. Raising the ceiling is a code edit that only review catches.
const replayGapCeiling = 31

// replayGapCapabilities pins the gap: the exact outOfScope keys of
// replayedCapabilities, so a new store-probed capability without a handler
// probe fails here instead of slipping into the unaudited set unnoticed.
var replayGapCapabilities = []string{
	"admission_decisions.list",
	"audit.events.list", "audit.summary.read",
	"aws_runtime_drift.findings.list", "cloud_runtime_drift.readback.list",
	"code_flow.cfg_summary", "code_flow.pdg_summary",
	"code_flow.reaching_def", "code_flow.taint_path",
	"documentation_evidence_packet.freshness", "documentation_evidence_packet.read",
	"documentation_findings.aggregate",
	"freshness.generation_lifecycle",
	"incident.list", "incident.pagerduty.escalation_policies.list",
	"incident.pagerduty.oncall.read", "incident.pagerduty.services.list",
	"kubernetes.correlations.list", "observability.coverage.correlations.list",
	"kubernetes.resources.list", "kubernetes.resources.summary", "kubernetes.topology.get",
	"observability.dashboards.list", "observability.rules.list", "observability.signals.list",
	"replatforming.ownership.candidates", "replatforming.plan.readiness",
	"replatforming.rollups.readiness", "replatforming.selector_inventory",
	"terraform_config_state_drift.findings.list", "work_item.evidence.list",
}

// TestReplayGapInventory keeps the replay gap pinned and shrink-only. It runs
// the CheckWaivers ratchet over the store-probed capabilities (replayed or
// pinned, nothing else, no duplicates, length at the ceiling) and asserts the
// pinned list still equals the replay's out-of-scope set.
func TestReplayGapInventory(t *testing.T) {
	var required []string
	seen := map[string]bool{}
	for _, p := range probes() {
		if !seen[p.capability] {
			seen[p.capability] = true
			required = append(required, p.capability)
		}
	}
	covered, outOfScope := replayedCapabilities()
	var coveredList []string
	for capability := range covered {
		coveredList = append(coveredList, capability)
	}
	for _, problem := range audit.CheckWaivers("replay-gap capability", required, coveredList, replayGapCapabilities, replayGapCeiling) {
		t.Error(problem)
	}
	var actual []string
	for capability := range outOfScope {
		actual = append(actual, capability)
	}
	sort.Strings(actual)
	want := append([]string(nil), replayGapCapabilities...)
	sort.Strings(want)
	if strings.Join(actual, "\n") != strings.Join(want, "\n") {
		t.Errorf("replay gap drifted: got %v, want %v", actual, want)
	}
}

// replayBlockedCapabilities returns the capabilities whose replays fail the
// replay rule against their declaration and their own exemptions. The rule is
// judged over all of one capability's replays together, as the honesty test
// judges them: its zero-read check is per route, so one shape that reads
// nothing beside shapes that read is not a failure.
func replayBlockedCapabilities(declared map[string][]string, replays []toolReplay, exempt map[string]map[string]string) map[string]bool {
	byCapability := map[string][]toolReplay{}
	for _, r := range replays {
		byCapability[r.capability] = append(byCapability[r.capability], r)
	}
	blocked := map[string]bool{}
	for capability, group := range byCapability {
		// Only the group's own exemptions apply: toolReplayProblems reports
		// an exemption of a capability absent from the group as stale.
		own := map[string]map[string]string{capability: exempt[capability]}
		if len(toolReplayProblems(declared, group, own)) > 0 {
			blocked[capability] = true
		}
	}
	return blocked
}
