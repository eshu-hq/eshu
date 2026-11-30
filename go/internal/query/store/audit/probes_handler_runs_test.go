// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// registeredProbeSet is buildHandlerProbes run once per test binary. Building
// the set drives every base probe (nameSelectorProbes asks each whether it
// names canonicalProbeRepo), and the set depends only on the tree, so every
// guard shares one build.
var registeredProbeSet = sync.OnceValue(buildHandlerProbes)

// probeRun is one recorded run of a handler probe: the handler it served, the
// statements and graph reads it issued, the route patterns its requests
// matched, and the classified used set and raw read count handlerUsed returns.
type probeRun struct {
	probe      handlerProbe
	handler    mounter
	statements []audit.Statement
	graphReads []audit.GraphRead
	routes     []string
	used       audit.Used
	reads      int
}

// runProbe drives p once on fresh recorders with its matched routes recorded.
// Recording the routes changes nothing a handler sees: serve appends to the
// slice the context carries and sends the same request.
func runProbe(p handlerProbe) probeRun {
	sql, graph := &audit.Recorder{}, &audit.GraphRecorder{}
	var routes []string
	h := p.run(context.WithValue(context.Background(), routeRecorderKey{}, &routes), sql, graph)
	statements, reads := sql.Statements(), graph.Reads()
	return probeRun{
		probe: p, handler: h, statements: statements, graphReads: reads, routes: routes,
		used:  audit.Union(classifyStatements(statements...), audit.ClassifyGraph(reads...)),
		reads: len(statements) + len(reads),
	}
}

// runProbes drives each probe once, in order. A seeded pair passes its planted
// probes here, so a planted probe is always driven live, never read from
// registeredProbeRuns.
func runProbes(probes []handlerProbe) []probeRun {
	out := make([]probeRun, len(probes))
	for i, p := range probes {
		out[i] = runProbe(p)
	}
	return out
}

// registeredProbeRuns is every registered probe (handlerProbes) driven once
// per test binary, in registration order: the honesty audit, the
// reads-a-store, route, port and kind guards, the probe replays and the
// seeded pairs over registered probes read one measurement instead of each
// driving and classifying the whole set again. A probe's run depends only on
// the probe, never on the declaration a guard checks it against. Callers must
// not modify the result.
var registeredProbeRuns = sync.OnceValue(func() []probeRun {
	return runProbes(registeredProbeSet())
})

// registeredRunsOf returns the registered runs of one capability.
func registeredRunsOf(capability string) []probeRun {
	return slices.DeleteFunc(slices.Clone(registeredProbeRuns()), func(r probeRun) bool {
		return r.probe.capability != capability
	})
}

// usesOf is the use function handlerProbeProblemsOf takes, over runs.
func usesOf(runs []probeRun) func(int) probeUse {
	return func(i int) probeUse { return probeUse{used: runs[i].used, reads: runs[i].reads} }
}

// probesOf returns the probes of runs, in order.
func probesOf(runs []probeRun) []handlerProbe {
	out := make([]handlerProbe, len(runs))
	for i, r := range runs {
		out[i] = r.probe
	}
	return out
}

// registeredRunsFor returns the registered run of each probe in probes, in
// order, matched by capability and variant. A seeded pair that names a subset
// of the registered probes (one family, with its scoped grants) reads their
// runs here instead of driving them again. It fails the test when a probe is
// not registered exactly once under its capability and variant, so a subset
// that drifts from the registered set is caught rather than read from the
// wrong run.
func registeredRunsFor(t testing.TB, probes []handlerProbe) []probeRun {
	t.Helper()
	byKey := map[[2]string][]probeRun{}
	for _, r := range registeredProbeRuns() {
		key := [2]string{r.probe.capability, r.probe.variant}
		byKey[key] = append(byKey[key], r)
	}
	out := make([]probeRun, 0, len(probes))
	for _, p := range probes {
		runs := byKey[[2]string{p.capability, p.variant}]
		if len(runs) != 1 {
			t.Fatalf("%s / %s is registered %d times, want once", p.capability, p.variant, len(runs))
		}
		out = append(out, runs[0])
	}
	return out
}
