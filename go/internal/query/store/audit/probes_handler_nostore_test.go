// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// statusFixed is the answering-store token of a read that touches no Eshu
// store: static policy, a generated artifact, a caller-supplied derivation, or
// an external backend. Classify never emits it, so it never excuses a read.
const statusFixed = "status_fixed"

// secondWiringSuffix labels the variant of a no-store probe built in its
// handler's second wiring state.
const secondWiringSuffix = ", second wiring state"

// noStoreProbe drives one route of a capability that declares exactly
// [status_fixed]. Such a capability counts as probed only when every route
// and replayed tool shape reads nothing, so a no-store probe inverts the
// handler probe rule: any SQL statement or graph read fails, even one that
// classifies to no store (a structural or system-catalog read). It joins
// handlerProbes() through noStoreHandlerProbes in both wiring states, so the
// name-selector, graph-hit and scoped-grant derivations, the route coverage
// guard, the port guard and the tool replay all apply to it unchanged.
type noStoreProbe struct {
	capability, variant string
	// target and body are the request; an empty body sends a GET. accept,
	// when set, is the request's Accept header (an SSE variant).
	target, body, accept string
	// status is the response code the unscoped, graph-empty request must
	// answer in both wiring states; zero means any 2xx. Name a refusal code
	// only for a probe of the refusal branch itself.
	status int
	// build wires the handler like production on the probe's recorders.
	// second selects the handler's second wiring state, as the tool replay
	// does (the code handler's local authoritative profile, the supply chain
	// winners read gate on); a handler with one wiring state ignores it.
	build func(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) mounter
}

// noStoreProbeFamilies lists every no-store probe family, one function per
// family. A family adds one line here and keeps its probes in its own
// probes_handler_*_test.go file. delegatedNoStoreProbes joins the answer
// probes of every capability whose row declares exactly [delegated].
var noStoreProbeFamilies = []func() []noStoreProbe{
	l1NoStoreProbes,
	delegatedNoStoreProbes,
}

// noStoreProbes runs every family in noStoreProbeFamilies.
func noStoreProbes() []noStoreProbe {
	var out []noStoreProbe
	for _, family := range noStoreProbeFamilies {
		out = append(out, family()...)
	}
	return out
}

// handlerProbes returns p as a handler probe in each wiring state.
func (p noStoreProbe) handlerProbes() []handlerProbe {
	out := make([]handlerProbe, 0, 2)
	for _, second := range []bool{false, true} {
		suffix := ""
		if second {
			suffix = secondWiringSuffix
		}
		out = append(out, handlerProbe{p.capability, p.variant + suffix, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serveAccept(ctx, p.build(sql, graph, second), p.target, p.body, p.accept)
		}})
	}
	return out
}

// noStoreHandlerProbes is the handlerProbeFamilies entry of the no-store kind.
func noStoreHandlerProbes() []handlerProbe {
	var out []handlerProbe
	for _, p := range noStoreProbes() {
		out = append(out, p.handlerProbes()...)
	}
	return out
}

// noStoreCapabilities names the capabilities a no-store probe drives.
func noStoreCapabilities() map[string]bool {
	out := map[string]bool{}
	for _, p := range noStoreProbes() {
		out[p.capability] = true
	}
	return out
}

// noReadVariants returns p in every state a no-read check runs, the states
// handlerProbes() derives for a base probe: both wiring states, a repository
// name for a probe that names canonicalProbeRepo, the graph empty and
// answering hitRow, and an unscoped caller and each scoped grant.
func noReadVariants(p noStoreProbe) []handlerProbe {
	base := p.handlerProbes()
	base = append(base, nameSelectorProbes(base)...)
	base = append(base, graphHitProbes(base)...)
	return append(base, scopedGrantProbes(base)...)
}

// delegatedToken is the answering-store token of a capability whose own
// handler reads no store and answers by dispatching other capabilities'
// read-only MCP tools in-process (capabilitycatalog.AnsweringStoreDelegated).
const delegatedToken = capabilitycatalog.AnsweringStoreDelegated

// noStoreToken returns the declaration's no-store token when the declaration
// is exactly [status_fixed] or exactly [delegated], and "" otherwise. Both
// tokens hold the capability's own routes to zero recorded reads; delegated
// also needs a probe that captures its inner dispatches
// (probes_handler_delegated_test.go). A declaration that names status_fixed
// beside a store is audited like any other: its probes must read, and only
// the stores it names. The matrix never loads delegated beside another token.
func noStoreToken(stores []string) string {
	if len(stores) == 1 && (stores[0] == statusFixed || stores[0] == delegatedToken) {
		return stores[0]
	}
	return ""
}

// supplyChainBuild is wiredSupplyChainHandler as a no-store probe builder; its
// second wiring state turns the impact winners read gate on.
func supplyChainBuild(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) mounter {
	return wiredSupplyChainHandler(sql, graph, second)
}

// handlerProbeProblems is the handler half of the honesty rule as a pure
// function over the probes it runs, so the seeded pairs can plant each
// failure. It reports a probe of a capability the matrix lacks, a kind that
// does not match the declaration (a no-store probe of a store-declaring
// capability, or a status_fixed capability probed only by ordinary probes),
// any read of a no-store (status_fixed or delegated) capability, an ordinary unscoped probe that
// reads nothing, and a read the declaration does not name. noStore names the
// capabilities a no-store probe drives.
func handlerProbeProblems(declared map[string][]string, noStore map[string]bool, probes []handlerProbe) []string {
	return handlerProbeProblemsOf(declared, noStore, probes, func(i int) probeUse {
		used, reads := handlerUsed(probes[i])
		return probeUse{used: used, reads: reads}
	})
}

// probeUse is one handler probe's recorded reads: the classified stores and
// the raw read count handlerUsed returns.
type probeUse struct {
	used  audit.Used
	reads int
}

// measureProbes drives each probe once. A seeded pair that checks several
// planted declarations against one probe set measures it once and passes the
// result to handlerProbeProblemsOf, instead of driving every handler again for
// each declaration.
func measureProbes(probes []handlerProbe) func(int) probeUse {
	uses := make([]probeUse, len(probes))
	for i, p := range probes {
		used, reads := handlerUsed(p)
		uses[i] = probeUse{used: used, reads: reads}
	}
	return func(i int) probeUse { return uses[i] }
}

// handlerProbeProblemsOf is handlerProbeProblems with the reads of probes[i]
// supplied by use(i), so the caller decides whether to drive or reuse them.
func handlerProbeProblemsOf(declared map[string][]string, noStore map[string]bool, probes []handlerProbe,
	use func(int) probeUse,
) []string {
	var problems []string
	kindReported := map[string]bool{}
	for i, p := range probes {
		stores, ok := declared[p.capability]
		if !ok {
			problems = append(problems, fmt.Sprintf("handler probe names capability %q, which is not in the matrix", p.capability))
			continue
		}
		token := noStoreToken(stores)
		fixed := token != ""
		if fixed != noStore[p.capability] && !kindReported[p.capability] {
			kindReported[p.capability] = true
			if fixed {
				problems = append(problems, fmt.Sprintf("%s declares only %s: probe it with a no-store probe "+
					"(noStoreProbeFamilies), which runs every wiring state", p.capability, token))
			} else {
				problems = append(problems, fmt.Sprintf("%s: a no-store probe drives it but it declares %v; "+
					"a no-store probe needs exactly [status_fixed] or [delegated]", p.capability, stores))
			}
		}
		measured := use(i)
		used, reads := measured.used, measured.reads
		if fixed {
			if reads != 0 {
				problems = append(problems, fmt.Sprintf("%s / %s issued %d reads but declares only %s: "+
					"%s never excuses a recorded read; declare the store the route reads", p.capability, p.variant, reads, token, token))
			}
			continue
		}
		if reads == 0 && !scopedVariant(p.variant) {
			problems = append(problems, fmt.Sprintf("%s / %s issued no read: the probe drives nothing", p.capability, p.variant))
			continue
		}
		for _, violation := range audit.UndeclaredFor(p.capability, stores, used) {
			problems = append(problems, fmt.Sprintf("%s / %s reads %s but declares %v", p.capability, p.variant, violation, stores))
		}
	}
	return problems
}

// noStoreAnswerProblems reports a no-store probe whose unscoped, graph-empty
// request does not answer its expected status in either wiring state, and a
// route whose every no-store probe of a capability names a refusal status. A
// route that refuses before it answers reads nothing on any path, so without
// these checks a refused request would stand in for the answer path.
func noStoreAnswerProblems(probes []noStoreProbe) []string {
	var problems []string
	answered := map[string]map[string]bool{}
	refusals := map[string]map[string][]int{}
	for _, p := range probes {
		for _, second := range []bool{false, true} {
			mux := http.NewServeMux()
			p.build(&audit.Recorder{}, &audit.GraphRecorder{}, second).Mount(mux)
			method := http.MethodGet
			if p.body != "" {
				method = http.MethodPost
			}
			request := httptest.NewRequest(method, p.target, strings.NewReader(p.body))
			if p.accept != "" {
				request.Header.Set("Accept", p.accept)
			}
			if !second {
				_, pattern := mux.Handler(request)
				if answered[p.capability] == nil {
					answered[p.capability], refusals[p.capability] = map[string]bool{}, map[string][]int{}
				}
				if p.status == 0 {
					answered[p.capability][pattern] = true
				} else {
					refusals[p.capability][pattern] = append(refusals[p.capability][pattern], p.status)
				}
			}
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			code := response.Code
			if (p.status == 0 && (code < 200 || code > 299)) || (p.status != 0 && code != p.status) {
				want := "a 2xx"
				if p.status != 0 {
					want = fmt.Sprint(p.status)
				}
				problems = append(problems, fmt.Sprintf("%s / %s answered %d (second wiring state %v), want %s: "+
					"probe the answer path, or name the refusal in status", p.capability, p.variant, code, second, want))
			}
		}
	}
	for _, capability := range sortedKeys(refusals) {
		for _, pattern := range sortedKeys(refusals[capability]) {
			if !answered[capability][pattern] {
				problems = append(problems, fmt.Sprintf("%s: every no-store probe of %s names a refusal status %v; "+
					"add one that drives its 2xx answer, which is the path that could read a store",
					capability, pattern, refusals[capability][pattern]))
			}
		}
	}
	return problems
}

// noStoreReplayBuilders returns one handler per distinct type the no-store
// probes build, so the tool replay serves their routes without a second list.
func noStoreReplayBuilders(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) []mounter {
	var out []mounter
	seen := map[reflect.Type]bool{}
	for _, p := range noStoreProbes() {
		h := p.build(sql, graph, second)
		if kind := reflect.TypeOf(h); !seen[kind] {
			seen[kind] = true
			out = append(out, h)
		}
	}
	return out
}

// noStoreBuilderProblems reports two no-store probes that build one handler
// type with different builder functions. noStoreReplayBuilders keeps one
// handler per type, so a second builder would let the tool replay serve a
// route through a wiring no probe of that route uses.
func noStoreBuilderProblems(probes []noStoreProbe) []string {
	type first struct {
		builder uintptr
		label   string
	}
	seen := map[reflect.Type]first{}
	var problems []string
	for _, p := range probes {
		kind := reflect.TypeOf(p.build(&audit.Recorder{}, &audit.GraphRecorder{}, false))
		builder := reflect.ValueOf(p.build).Pointer()
		label := p.capability + " / " + p.variant
		prior, ok := seen[kind]
		switch {
		case !ok:
			seen[kind] = first{builder, label}
		case prior.builder != builder:
			problems = append(problems, fmt.Sprintf("%s builds %s with a different builder than %s: "+
				"give each handler type one no-store builder", label, kind, prior.label))
		}
	}
	return problems
}
