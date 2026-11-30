// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// storeRun is one store probe (probes()) driven in each state it needs: on a
// default Recorder, and again on a Found Recorder when the first run scanned
// a default-false noFrom answer (an EXISTS that found nothing). The two runs
// are read as one: their statements and answers, in run order.
type storeRun struct {
	probe      probe
	statements []audit.Statement
	answers    []audit.Answer
	found      bool
}

// runStoreProbe drives p in the default state and, when that run recorded a
// default-false answer, in the Found state. Several EXISTS in one probe all
// answer false, then all true: mixed truth across them is a named limit.
func runStoreProbe(p probe) storeRun {
	recorder := &audit.Recorder{}
	p.run(context.Background(), recorder)
	out := storeRun{probe: p, statements: recorder.Statements(), answers: recorder.Answers()}
	if recorder.DefaultFalse() == 0 {
		return out
	}
	found := &audit.Recorder{Found: true}
	p.run(context.Background(), found)
	out.found = true
	out.statements = append(out.statements, found.Statements()...)
	out.answers = append(out.answers, found.Answers()...)
	return out
}

// registeredStoreRuns is every store probe driven once per test binary, in
// probes() order. Callers must not modify the result.
var registeredStoreRuns = sync.OnceValue(func() []storeRun {
	ps := probes()
	out := make([]storeRun, len(ps))
	for i, p := range ps {
		out[i] = runStoreProbe(p)
	}
	return out
})
