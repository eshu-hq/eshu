// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"bytes"
	"context"
	"io"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// captureRunner runs inner once and keeps its stdout, then replays those
// bytes without a process. The host parses, admits, and writes the replayed
// stream exactly as it did the live one, so the gap between the two
// benchmarks is the process boundary plus the plugin's own work.
type captureRunner struct {
	inner    extensionhost.Runner
	captured []byte
}

func (r *captureRunner) Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error {
	if r.captured == nil {
		var buf bytes.Buffer
		if err := r.inner.Run(ctx, request, &buf, stderr); err != nil {
			return err
		}
		r.captured = buf.Bytes()
	}
	_, err := stdout.Write(r.captured)
	return err
}

// discardWriters accepts every write and keeps nothing, so the benchmarks
// time the host and the plugin rather than a graph model.
type discardWriters struct{}

func (discardWriters) WriteNodes(context.Context, generic.NodeWriteSpec, []map[string]any, generic.Provenance) error {
	return nil
}

func (discardWriters) RetractNodes(context.Context, generic.NodeRetractSpec, []map[string]any) error {
	return nil
}

func (discardWriters) WriteEdges(context.Context, generic.EdgeWriteSpec, []map[string]any, generic.Provenance) error {
	return nil
}

func (discardWriters) RetractEdgesByPairs(context.Context, generic.EdgePairRetractSpec, []map[string]any) error {
	return nil
}

// benchClaim is one fixed claim, so the request bytes, and therefore the
// captured reply, are identical on every iteration.
var benchClaim = pilotClaim("gen-2", 1, time.Now().Add(24*time.Hour))

func benchmarkHost(b *testing.B, runner extensionhost.Runner) {
	_, gen2 := corpus(b)
	host := newPilotHost(b, runner, staticGrants(pilotGrants(b)), discardWriters{})
	in := extensionhost.Input{Claim: benchClaim, Facts: gen2}
	if res, err := host.Run(context.Background(), in); err != nil || res.State != reducer.StateComplete {
		b.Fatalf("warm-up run: %v %+v", err, res)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := host.Run(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(gen2)), "facts/op")
}

// BenchmarkHostProcessRunner is host.Run with the real pilot binary: spawn,
// stdin request, plugin decode and reduce, NDJSON stdout, host admission,
// and graph writes.
func BenchmarkHostProcessRunner(b *testing.B) {
	benchmarkHost(b, extensionhost.ProcessRunner{Command: pilotBinary(b)})
	reportChildMaxRSS(b)
}

// BenchmarkHostInProcessReplay is the same host.Run fed the pilot's captured
// stdout in process: no child, no plugin work.
func BenchmarkHostInProcessReplay(b *testing.B) {
	benchmarkHost(b, &captureRunner{inner: extensionhost.ProcessRunner{Command: pilotBinary(b)}})
}

// reportChildMaxRSS reports the peak resident set of the largest waited-for
// child. getrusage reports ru_maxrss in bytes on darwin and in KiB on linux.
// It is only reported for a prebuilt binary: otherwise the go build child
// that produced the pilot would dominate the figure.
func reportChildMaxRSS(b *testing.B) {
	if os.Getenv(pilotBinaryEnv) == "" {
		b.Logf("set %s to a prebuilt pilot to report child max RSS", pilotBinaryEnv)
		return
	}
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru); err != nil {
		b.Logf("getrusage: %v", err)
		return
	}
	rss := float64(ru.Maxrss)
	if runtime.GOOS != "darwin" {
		rss *= 1024
	}
	b.ReportMetric(rss/(1<<20), "child-maxrss-MiB")
}
