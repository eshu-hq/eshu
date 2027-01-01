// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

// The test binary doubles as the plugin: when helperModeEnv is set, TestMain
// runs the named helper mode instead of the tests. The host therefore launches
// a real subprocess and reads its real stdout.
const (
	helperModeEnv = "ESHU_REDUCER_HELPER_MODE"
	helperFileEnv = "ESHU_REDUCER_HELPER_FILE"
	helperOutEnv  = "ESHU_REDUCER_HELPER_OUT"
)

// helperSpec is the JSON the emit mode reads from helperFileEnv.
type helperSpec struct {
	Nodes     []reducer.NodeIntent    `json:"nodes"`
	Edges     []reducer.EdgeIntent    `json:"edges"`
	Findings  []reducer.FindingIntent `json:"findings"`
	State     reducer.State           `json:"state"`
	Telemetry *reducer.Telemetry      `json:"telemetry"`
}

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	os.Exit(m.Run())
}

func runHelper(mode string) int {
	switch mode {
	case "emit":
		return helperEmit()
	case "raw":
		return helperRaw()
	case "env":
		return helperEnv()
	case "sleep":
		time.Sleep(time.Minute)
		return 0
	case "exit":
		fmt.Fprintln(os.Stderr, "boom")
		return 3
	case "flood":
		chunk := strings.Repeat("x", 1<<16)
		for i := 0; i < 64; i++ {
			fmt.Print(chunk)
		}
		return 0
	default:
		return 2
	}
}

func helperEmit() int {
	var spec helperSpec
	raw, err := os.ReadFile(os.Getenv(helperFileEnv))
	if err != nil || json.Unmarshal(raw, &spec) != nil {
		return 2
	}
	handler := func(_ context.Context, req reducer.Request, em *stream.Emitter) (stream.Terminal, error) {
		for _, n := range spec.Nodes {
			if err := em.EmitNode(n); err != nil {
				return stream.Terminal{}, err
			}
		}
		for _, e := range spec.Edges {
			if err := em.EmitEdge(e); err != nil {
				return stream.Terminal{}, err
			}
		}
		for _, f := range spec.Findings {
			if err := em.EmitFinding(f); err != nil {
				return stream.Terminal{}, err
			}
		}
		state := spec.State
		if state == "" {
			state = reducer.StateComplete
		}
		if state != reducer.StateComplete {
			if err := em.EmitStatus(reducer.Status{Class: reducer.StatusFailure, FailureClass: "helper", RetryAfterSeconds: 5}); err != nil {
				return stream.Terminal{}, err
			}
		}
		return stream.Terminal{
			ProtocolVersion: reducer.ProtocolVersionV1Alpha1, State: state, Claim: req.Claim,
			Generation:  reducer.Generation{ID: req.Claim.GenerationID},
			IntentCount: em.IntentCount(), StatusCount: em.StatusCount(), Telemetry: spec.Telemetry,
		}, nil
	}
	err = stream.Run(context.Background(), os.Stdin, os.Stdout, handler,
		stream.RunOptions{MaxRequestBytes: stream.DefaultMaxRequestBytes, MaxFrameBytes: stream.DefaultMaxFrameBytes})
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper:", err)
		return 1
	}
	return 0
}

// helperRaw replays NDJSON lines from a file, filling the claim of any terminal
// frame whose claim is empty from the request on stdin. That lets a test hand
// the host deliberately malformed streams that the SDK emitter would refuse.
func helperRaw() int {
	req, err := stream.DecodeRequest(mustReadAll(os.Stdin))
	if err != nil {
		return 2
	}
	file, err := os.Open(os.Getenv(helperFileEnv))
	if err != nil {
		return 2
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 8<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		var frame map[string]any
		if json.Unmarshal(line, &frame) == nil && frame["type"] == "terminal" {
			if term, ok := frame["terminal"].(map[string]any); ok {
				if claim, _ := term["claim"].(map[string]any); claim["component_id"] == "" {
					claimJSON, _ := json.Marshal(req.Claim)
					var filled any
					_ = json.Unmarshal(claimJSON, &filled)
					term["claim"] = filled
					line, _ = json.Marshal(frame)
				}
			}
		}
		fmt.Printf("%s\n", line)
	}
	return 0
}

func helperEnv() int {
	if err := os.WriteFile(os.Getenv(helperOutEnv), []byte(strings.Join(os.Environ(), "\n")), 0o600); err != nil {
		return 2
	}
	req, err := stream.DecodeRequest(mustReadAll(os.Stdin))
	if err != nil {
		return 2
	}
	var buf bytes.Buffer
	em, _ := stream.NewEmitter(&buf, stream.EmitterOptions{MaxFrameBytes: stream.DefaultMaxFrameBytes, Quotas: req.Quotas, Contract: &req.Contract})
	_ = em.EmitTerminal(stream.Terminal{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1, State: reducer.StateComplete, Claim: req.Claim,
		Generation: reducer.Generation{ID: req.Claim.GenerationID},
	})
	fmt.Print(buf.String())
	return 0
}

func mustReadAll(r interface{ Read([]byte) (int, error) }) []byte {
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(readerFunc(r.Read))
	return buf.Bytes()
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// helperRunner builds a ProcessRunner that re-executes the test binary in mode.
func helperRunner(t *testing.T, mode string, spec any) ProcessRunner {
	t.Helper()
	env := []string{helperModeEnv + "=" + mode}
	if spec != nil {
		path := t.TempDir() + "/spec.json"
		var raw []byte
		switch typed := spec.(type) {
		case string:
			raw = []byte(typed)
		default:
			var err error
			if raw, err = json.Marshal(typed); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		env = append(env, helperFileEnv+"="+path)
	}
	return ProcessRunner{Command: os.Args[0], Env: env}
}
