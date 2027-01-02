// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
)

// The corpus is the shared fixture for this module's tests and for the core
// end-to-end proof in go/internal/reducer/extensionhost/pilot, which cannot
// import this module and reads testdata/ instead. Regenerate both files with
//
//	go test -run TestCorpusGolden -update
var update = flag.Bool("update", false, "rewrite testdata/corpus.json and testdata/golden.json")

const (
	corpusUsers  = 10
	corpusLayers = 6
	corpusWidth  = 10
)

// buildCorpus returns a layered trust graph: every role in layer l trusts two
// principals in layer l-1 (users for layer 0), some roles also trust a role
// two layers down, and roles 0 and 1 (7 and 8) of each layer trust each
// other, which closes cycles. Noise statements (Deny, inline, a service principal, a
// wildcard) resolve to nothing. Every eleventh trust fact and two role
// resources are tombstoned. The shortest chain from any source is at most
// corpusLayers+1 hops, inside MaxHops.
func buildCorpus() []reducer.Fact {
	var facts []reducer.Fact
	roleName := func(layer, i int) string { return fmt.Sprintf("l%d-r%d", layer, i) }
	prev := func(layer, i, k int) string {
		if layer == 0 {
			return userARN(fmt.Sprintf("u%d", (i+k)%corpusUsers))
		}
		return roleARN(roleName(layer-1, (i*3+k*7)%corpusWidth))
	}
	for u := 0; u < corpusUsers; u++ {
		facts = append(facts, user(fmt.Sprintf("u%d", u)))
	}
	trustN := 0
	for layer := 0; layer < corpusLayers; layer++ {
		for i := 0; i < corpusWidth; i++ {
			name := roleName(layer, i)
			res := role(name)
			if (layer == 2 && i == 4) || (layer == 4 && i == 8) {
				res.Tombstone = true
			}
			facts = append(facts, res)
			principals := []string{prev(layer, i, 0), prev(layer, i, 1)}
			if layer >= 2 && i%3 == 0 {
				principals = append(principals, roleARN(roleName(layer-2, (i+5)%corpusWidth)))
			}
			// Roles 0<->1 and 7<->8 in every layer trust each other: 2-cycles.
			switch i % 7 {
			case 0:
				principals = append(principals, roleARN(roleName(layer, i+1)))
			case 1:
				principals = append(principals, roleARN(roleName(layer, i-1)))
			}
			f := trust(name, name, principals...)
			trustN++
			if trustN%11 == 0 {
				f.Tombstone = true
			}
			facts = append(facts, f)
		}
	}
	deny := trust("noise-deny", roleName(3, 3), userARN("u0"))
	deny.Payload["effect"] = "Deny"
	inline := trust("noise-inline", roleName(3, 4), userARN("u1"))
	inline.Payload["policy_source"] = "inline"
	facts = append(facts, deny, inline,
		trust("noise-service", roleName(1, 1), "lambda.amazonaws.com"),
		trust("noise-wildcard", roleName(1, 2), "arn:aws:iam::"+testAccount+":role/*"))
	return facts
}

// live returns the prior generation: the same facts with no tombstones.
func liveOnly(facts []reducer.Fact) []reducer.Fact {
	out := make([]reducer.Fact, len(facts))
	for i, f := range facts {
		f.Tombstone = false
		out[i] = f
	}
	return out
}

// GoldenSet summarises one canonical intent set: its size and the SHA-256 of
// its sorted canonical lines ("from>to|hops|via,..." for upserts,
// "from>to" for retracts).
type GoldenSet struct {
	Count  int    `json:"count"`
	SHA256 string `json:"sha256"`
}

// Golden is testdata/golden.json.
type Golden struct {
	Gen1Upserts  GoldenSet `json:"gen1_upserts"`
	Gen2Upserts  GoldenSet `json:"gen2_upserts"`
	Gen2Retracts GoldenSet `json:"gen2_retracts"`
}

func canonicalLines(intents []reducer.Intent, op reducer.Op) []string {
	var lines []string
	for _, in := range intents {
		e := in.(reducer.EdgeIntent)
		if e.Op != op {
			continue
		}
		line := e.From.Identity["uid"] + ">" + e.To.Identity["uid"]
		if op == reducer.OpUpsert {
			var via []string
			for _, v := range e.Properties["via"].([]any) {
				via = append(via, v.(string))
			}
			line += "|" + strconv.Itoa(e.Properties["hop_count"].(int)) + "|" + strings.Join(via, ",")
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

func goldenSet(lines []string) GoldenSet {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return GoldenSet{Count: len(lines), SHA256: hex.EncodeToString(sum[:])}
}

func TestCorpusGolden(t *testing.T) {
	corpus := buildCorpus()
	gen1, err := Reduce(context.Background(), testRequest(t, liveOnly(corpus)...))
	if err != nil {
		t.Fatal(err)
	}
	gen2, err := Reduce(context.Background(), testRequest(t, corpus...))
	if err != nil {
		t.Fatal(err)
	}
	got := Golden{
		Gen1Upserts:  goldenSet(canonicalLines(gen1, reducer.OpUpsert)),
		Gen2Upserts:  goldenSet(canonicalLines(gen2, reducer.OpUpsert)),
		Gen2Retracts: goldenSet(canonicalLines(gen2, reducer.OpRetract)),
	}
	if *update {
		writeJSON(t, "testdata/corpus.json", corpus)
		writeJSON(t, "testdata/golden.json", got)
	}
	var stored []reducer.Fact
	readJSON(t, "testdata/corpus.json", &stored)
	if len(stored) != len(corpus) {
		t.Fatalf("testdata/corpus.json has %d facts, generator %d: run with -update", len(stored), len(corpus))
	}
	var want Golden
	readJSON(t, "testdata/golden.json", &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("golden = %+v\nwant %+v", got, want)
	}
	if got.Gen1Upserts.Count == 0 || got.Gen2Retracts.Count == 0 || got.Gen2Upserts.Count >= got.Gen1Upserts.Count {
		t.Fatalf("corpus must exercise upserts and retracts: %+v", got)
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// BenchmarkReduce is the in-process baseline: the pure closure over the
// corpus with no process launch, encoding, or pipe.
func BenchmarkReduce(b *testing.B) {
	req := testRequest(b, buildCorpus()...)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Reduce(context.Background(), req); err != nil {
			b.Fatal(err)
		}
	}
}
