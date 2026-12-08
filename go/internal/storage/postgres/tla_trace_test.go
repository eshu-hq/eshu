// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TLA+ trace emission for live queue tests (#12387). This file is test-only:
// when ESHU_TLA_TRACE_OUT is set, the live tests in tla_trace_live_test.go
// record every ReducerLease and ProjectorGeneration statement they drive as
// canonical NDJSON, and scripts/verify-formal-specs.sh --trace-validate
// checks the recording against specs/formal/Trace*.tla. Production code
// never imports or calls any of this.
//
// The env var names a path prefix, not a file: each spec gets its own
// recording at <prefix>.<Spec>.ndjson so one test run cannot interleave two
// specs' sequence numbers into one file.

// tlaReducerTraceRecord is one NDJSON line for TraceReducerLease. Field order
// is the canonical record shape the verifier's converter requires.
type tlaReducerTraceRecord struct {
	Spec     string `json:"spec"`
	Seq      int    `json:"seq"`
	Action   string `json:"action"`
	Worker   string `json:"worker"`
	Row      string `json:"row"`
	Status   string `json:"status"`
	Tok      int    `json:"tok"`
	Accepted bool   `json:"accepted"`
}

// tlaProjectorTraceRecord is one NDJSON line for TraceProjectorGeneration.
type tlaProjectorTraceRecord struct {
	Spec     string `json:"spec"`
	Seq      int    `json:"seq"`
	Action   string `json:"action"`
	Worker   string `json:"worker"`
	Gen      string `json:"gen"`
	Status   string `json:"status"`
	GStatus  string `json:"gstatus"`
	Attempt  int    `json:"attempt"`
	Fence    int64  `json:"fence"`
	Accepted bool   `json:"accepted"`
}

// tlaTraceRecorder assigns model identities (r1/r2, g1/g2 by first-seen
// order, the fence-token ordinal per row) and appends records to an optional
// NDJSON sink. Tests name the model worker ("w1"/"w2") explicitly by claim
// role because a real lease_owner is one process literal shared by holders.
type tlaTraceRecorder struct {
	t    *testing.T
	spec string
	path string

	mu        sync.Mutex
	file      *os.File
	seq       int
	rows      map[string]string
	gens      map[string]string
	tokens    map[string][]string
	reducer   []tlaReducerTraceRecord
	projector []tlaProjectorTraceRecord
}

// newTLATraceRecorder builds a recorder for one trace spec. Without
// ESHU_TLA_TRACE_OUT it only collects records in memory, so tests assert the
// exact emissions even when no file is requested.
func newTLATraceRecorder(t *testing.T, spec string) *tlaTraceRecorder {
	t.Helper()
	r := &tlaTraceRecorder{
		t: t, spec: spec,
		rows: map[string]string{}, gens: map[string]string{}, tokens: map[string][]string{},
	}
	if prefix := os.Getenv("ESHU_TLA_TRACE_OUT"); prefix != "" {
		r.path = prefix + "." + spec + ".ndjson"
		f, err := os.Create(r.path)
		if err != nil {
			t.Fatalf("create TLA trace file %q: %v", r.path, err)
		}
		r.file = f
		t.Cleanup(func() { _ = f.Close() })
	}
	return r
}

// rowFor maps a work item ID to its model row, in first-seen order.
func (r *tlaTraceRecorder) rowFor(workItemID string) string {
	if row, ok := r.rows[workItemID]; ok {
		return row
	}
	if len(r.rows) >= 2 {
		r.t.Fatalf("TLA trace: third work item %q exceeds the model's two rows", workItemID)
	}
	row := fmt.Sprintf("r%d", len(r.rows)+1)
	r.rows[workItemID] = row
	return row
}

// genFor maps a generation ID to its model generation, in first-seen order.
func (r *tlaTraceRecorder) genFor(generationID string) string {
	if gen, ok := r.gens[generationID]; ok {
		return gen
	}
	if len(r.gens) >= 2 {
		r.t.Fatalf("TLA trace: third generation %q exceeds the model's two generations", generationID)
	}
	gen := fmt.Sprintf("g%d", len(r.gens)+1)
	r.gens[generationID] = gen
	return gen
}

// tokenOrdinal numbers the distinct fence tokens observed for one row in
// first-seen order (an empty token, for a never-claimed row, is 0). A claim
// that fails to advance last_attempt_at reuses the prior token string, so it
// reuses the prior ordinal and trace validation rejects the trace.
func (r *tlaTraceRecorder) tokenOrdinal(row, token string) int {
	if token == "" {
		return 0
	}
	seen := r.tokens[row]
	for i, other := range seen {
		if other == token {
			return i + 1
		}
	}
	r.tokens[row] = append(seen, token)
	return len(seen) + 1
}

func (r *tlaTraceRecorder) writeLine(record any) {
	if r.file == nil {
		return
	}
	line, err := json.Marshal(record)
	if err != nil {
		r.t.Fatalf("marshal TLA trace record: %v", err)
	}
	if _, err := fmt.Fprintf(r.file, "%s\n", line); err != nil {
		r.t.Fatalf("write TLA trace file %q: %v", r.path, err)
	}
}

// emitReducer records one reducer statement outcome. status is the observed
// post-statement fact_work_items.status ("running" is normalized to the
// model's "claimed") and lastAttemptAt the observed fence token.
func (r *tlaTraceRecorder) emitReducer(action, worker, workItemID, status string, lastAttemptAt time.Time, accepted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if status == "running" {
		status = "claimed"
	}
	token := ""
	if !lastAttemptAt.IsZero() {
		token = lastAttemptAt.UTC().Format(time.RFC3339Nano)
	}
	row := r.rowFor(workItemID)
	r.seq++
	rec := tlaReducerTraceRecord{
		Spec: r.spec, Seq: r.seq, Action: action, Worker: worker, Row: row,
		Status: status, Tok: r.tokenOrdinal(row, token), Accepted: accepted,
	}
	r.reducer = append(r.reducer, rec)
	r.writeLine(rec)
}

// emitProjector records one projector statement outcome with the observed
// work-row status, generation status, attempt_count, and scope claim fence.
func (r *tlaTraceRecorder) emitProjector(action, worker, generationID, status, gstatus string, attempt int, fence int64, accepted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if status == "running" {
		status = "claimed"
	}
	r.seq++
	rec := tlaProjectorTraceRecord{
		Spec: r.spec, Seq: r.seq, Action: action, Worker: worker,
		Gen: r.genFor(generationID), Status: status, GStatus: gstatus,
		Attempt: attempt, Fence: fence, Accepted: accepted,
	}
	r.projector = append(r.projector, rec)
	r.writeLine(rec)
}

func (r *tlaTraceRecorder) reducerRecords() []tlaReducerTraceRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tlaReducerTraceRecord(nil), r.reducer...)
}

func (r *tlaTraceRecorder) projectorRecords() []tlaProjectorTraceRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tlaProjectorTraceRecord(nil), r.projector...)
}

func TestTLATraceRecorderWritesCanonicalNDJSON(t *testing.T) {
	t.Setenv("ESHU_TLA_TRACE_OUT", filepath.Join(t.TempDir(), "trace"))
	rec := newTLATraceRecorder(t, "TraceReducerLease")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec.emitReducer("claim", "w1", "work-a", "running", at, true)
	rec.emitReducer("heartbeat", "w1", "work-a", "claimed", at, true)
	rec.emitReducer("ack", "w1", "work-a", "succeeded", at, true)
	if err := rec.file.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(rec.path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"spec":"TraceReducerLease","seq":1,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}`,
		`{"spec":"TraceReducerLease","seq":2,"action":"heartbeat","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}`,
		`{"spec":"TraceReducerLease","seq":3,"action":"ack","worker":"w1","row":"r1","status":"succeeded","tok":1,"accepted":true}`,
		"",
	}, "\n")
	if string(got) != want {
		t.Fatalf("trace file:\n got: %s\nwant: %s", got, want)
	}
}

func TestTLATraceRecorderWithoutEnvWritesNoFile(t *testing.T) {
	t.Setenv("ESHU_TLA_TRACE_OUT", "")
	rec := newTLATraceRecorder(t, "TraceProjectorGeneration")
	rec.emitProjector("claim", "w1", "gen-a", "running", "pending", 1, 1, true)
	if rec.path != "" || rec.file != nil {
		t.Fatalf("recorder path=%q file=%v, want no file sink", rec.path, rec.file)
	}
	records := rec.projectorRecords()
	if len(records) != 1 || records[0].Gen != "g1" || records[0].Status != "claimed" {
		t.Fatalf("records = %+v, want one normalized g1 claimed record", records)
	}
}

func TestTLATraceTokenOrdinalReusesUnadvancedToken(t *testing.T) {
	t.Setenv("ESHU_TLA_TRACE_OUT", "")
	rec := newTLATraceRecorder(t, "TraceReducerLease")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec.emitReducer("claim", "w1", "work-a", "claimed", at, true)
	rec.emitReducer("claim", "w2", "work-a", "claimed", at, true) // token not advanced
	rec.emitReducer("claim", "w2", "work-a", "claimed", at.Add(time.Microsecond), true)
	records := rec.reducerRecords()
	if got := []int{records[0].Tok, records[1].Tok, records[2].Tok}; fmt.Sprint(got) != "[1 1 2]" {
		t.Fatalf("token ordinals = %v, want [1 1 2]", got)
	}
}
