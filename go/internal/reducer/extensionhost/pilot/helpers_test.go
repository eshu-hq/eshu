// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pilot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

const (
	pilotProducer  = "dev.eshu.pilot.iam-role-chain"
	pilotDomain    = "iam_role_chain_closure"
	pilotScopeKind = "account"
	pilotScopeID   = "aws:123456789012"
	pilotSource    = "reducer/plugin/" + pilotProducer
)

// pilotDir is the standalone pilot module under the repository root.
func pilotDir(t testing.TB) string {
	t.Helper()
	return reporoot.Join(t, "examples", "reducers", "iam-role-chain")
}

const pilotBinaryEnv = "ESHU_PILOT_BINARY"

var (
	buildOnce sync.Once
	buildPath string
	buildErr  error
	buildDir  string
)

// pilotBinary builds the pilot once per test process, exactly as a standalone
// repository would: GOWORK=off so core's workspace cannot leak in, and
// -mod=readonly so go.mod and go.sum must already be complete.
//
// ESHU_PILOT_BINARY names a prebuilt binary instead, so a benchmark can read
// child resource usage without counting the go build child.
func pilotBinary(t testing.TB) string {
	t.Helper()
	if prebuilt := os.Getenv(pilotBinaryEnv); prebuilt != "" {
		return prebuilt
	}
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "eshu-pilot-bin-")
		if buildErr != nil {
			return
		}
		buildPath = filepath.Join(buildDir, "iam-role-chain")
		cmd := exec.Command("go", "build", "-trimpath", "-o", buildPath, "./cmd/iam-role-chain")
		cmd.Dir = pilotDir(t)
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build pilot: %w\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildPath
}

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func readPilotFile(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(pilotDir(t), name))
	if err != nil {
		t.Fatalf("read pilot %s: %v", name, err)
	}
	return raw
}

func pilotManifest(t testing.TB) conformance.Manifest {
	t.Helper()
	var m conformance.Manifest
	if err := yaml.Unmarshal(readPilotFile(t, "manifest.yaml"), &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	return m
}

// pilotGrants decodes grant.example.json into core's ReducerGrant, proving the
// example uses the real JSON tags, then moves the expiry to a day from now so
// the test never depends on the calendar.
func pilotGrants(t testing.TB) []reducercontract.ReducerGrant {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(string(readPilotFile(t, "grant.example.json"))))
	dec.DisallowUnknownFields()
	var grants []reducercontract.ReducerGrant
	if err := dec.Decode(&grants); err != nil {
		t.Fatalf("decode grant.example.json: %v", err)
	}
	if len(grants) != 2 {
		t.Fatalf("grant.example.json has %d grants, want label + edge type", len(grants))
	}
	for i := range grants {
		g := grants[i]
		if g.ProducerID != pilotProducer || g.Domain != pilotDomain || g.Scope != pilotScopeKind || !g.Surface.Valid() || g.Name == "" {
			t.Fatalf("grant %d = %+v", i, g)
		}
		grants[i].ExpiresAt = time.Now().Add(24 * time.Hour)
	}
	return grants
}

type staticGrants []reducercontract.ReducerGrant

func (s staticGrants) ReducerGrants() ([]reducercontract.ReducerGrant, error) { return s, nil }

// corpus loads testdata/corpus.json. gen1 is the prior generation (every
// fact live); gen2 is the corpus as committed, with tombstones.
func corpus(t testing.TB) (gen1, gen2 []reducer.Fact) {
	t.Helper()
	if err := json.Unmarshal(readPilotFile(t, "testdata/corpus.json"), &gen2); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	gen1 = make([]reducer.Fact, len(gen2))
	for i, f := range gen2 {
		f.Tombstone = false
		gen1[i] = f
	}
	return gen1, gen2
}

type goldenSet struct {
	Count  int    `json:"count"`
	SHA256 string `json:"sha256"`
}

type golden struct {
	Gen1Upserts  goldenSet `json:"gen1_upserts"`
	Gen2Upserts  goldenSet `json:"gen2_upserts"`
	Gen2Retracts goldenSet `json:"gen2_retracts"`
}

func pilotGolden(t testing.TB) golden {
	t.Helper()
	var g golden
	if err := json.Unmarshal(readPilotFile(t, "testdata/golden.json"), &g); err != nil {
		t.Fatalf("decode golden: %v", err)
	}
	return g
}

func digest(lines []string) goldenSet {
	sorted := slices.Clone(lines)
	slices.Sort(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return goldenSet{Count: len(sorted), SHA256: hex.EncodeToString(sum[:])}
}

func pilotClaim(generation string, attempt int, deadline time.Time) reducer.Claim {
	return reducer.Claim{
		ComponentID: pilotProducer, InstanceID: "pilot-1", Domain: pilotDomain,
		Scope:        reducer.Scope{ID: pilotScopeID, Kind: pilotScopeKind},
		GenerationID: generation, WorkItemID: "work-" + generation,
		FencingToken: fmt.Sprintf("fence-%s-%d", generation, attempt), Attempt: attempt, Deadline: deadline,
	}
}

func newPilotHost(t testing.TB, runner extensionhost.Runner, grants extensionhost.GrantSource, g extensionhostWriters) *extensionhost.Host {
	t.Helper()
	host, err := extensionhost.NewHost(extensionhost.Config{
		Manifest: pilotManifest(t), Runner: runner, Grants: grants, Nodes: g, Edges: g,
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	return host
}

// extensionhostWriters is the writer pair a host needs.
type extensionhostWriters interface {
	extensionhost.NodeWriter
	extensionhost.EdgeWriter
}
