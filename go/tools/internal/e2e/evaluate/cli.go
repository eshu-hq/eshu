// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// CLIRunner executes one eshu-cli subcommand and returns its stdout bytes.
type CLIRunner interface {
	Run(ctx context.Context, args []string) ([]byte, error)
}

// ExecCLIRunner invokes a compiled eshu-cli binary against a live eshu-api
// endpoint via ESHU_SERVICE_URL and ESHU_API_KEY.
type ExecCLIRunner struct {
	Binary     string
	ServiceURL string
	APIKey     string
	HomeDir    string
}

// Run executes the CLI binary with args and captures stdout.
func (r *ExecCLIRunner) Run(ctx context.Context, args []string) ([]byte, error) {
	// #nosec G204 -- operator-selected eshu-cli binary path and snapshot-defined argv.
	cmd := exec.CommandContext(ctx, r.Binary, args...)
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"ESHU_SERVICE_URL="+r.ServiceURL,
		"ESHU_API_KEY="+r.APIKey,
	)
	if r.HomeDir != "" {
		env = append(env, "ESHU_HOME="+r.HomeDir, "HOME="+r.HomeDir)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cli %v failed: %w (stderr: %s)", args, err, strings.TrimSpace(stderr.String()))
	}
	return bytes.TrimSpace(stdout.Bytes()), nil
}

// CheckCLI validates CLI parity metadata, executes every CLI query shape live
// against eshu-api, asserts each JSON response via goldengate.EvaluateQueryShape,
// and verifies result-count parity against any HTTP peer shape recorded in
// httpBodies.
func CheckCLI(ctx context.Context, runner CLIRunner, snap gg.Snapshot, httpBodies map[string][]byte, report *gg.Report) error {
	gg.EvaluateQuerySurfaceParity(snap, report)

	keys := make([]string, 0, len(snap.QueryShapes.CLI))
	for k := range snap.QueryShapes.CLI {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		shape := snap.QueryShapes.CLI[key]
		if len(shape.Command) == 0 {
			report.AddCheck("query", "cli:"+key, false, true, "CLI shape missing command argv")
			continue
		}
		output, err := runner.Run(ctx, shape.Command)
		if err != nil {
			report.AddCheck("query", "cli:"+key, false, true, err.Error())
			continue
		}
		finding := gg.EvaluateQueryShape("cli:"+key, shape, output)
		report.Add(finding)
		if !finding.OK {
			continue
		}
		checkCLIHTTPParity(key, shape, output, snap, httpBodies, report)
	}
	return nil
}

func checkCLIHTTPParity(
	key string,
	shape gg.QueryShape,
	cliBody []byte,
	snap gg.Snapshot,
	httpBodies map[string][]byte,
	report *gg.Report,
) {
	if shape.ResultsField == "" {
		return
	}
	cliCount, ok := jsonArrayFieldLen(cliBody, shape.ResultsField)
	if !ok {
		return
	}
	for _, peer := range shape.ParityWith {
		httpKey, isHTTP := strings.CutPrefix(peer, "http:")
		if !isHTTP {
			continue
		}
		peerBody, hasBody := httpBodies[httpKey]
		if !hasBody {
			continue
		}
		peerShape := snap.QueryShapes.HTTP[httpKey]
		peerField := peerShape.ResultsField
		if peerField == "" {
			peerField = shape.ResultsField
		}
		httpCount, peerOK := jsonArrayFieldLen(peerBody, peerField)
		if !peerOK {
			continue
		}
		report.AddCheck("query", "cli:"+key+":live_parity:"+httpKey,
			cliCount == httpCount, true,
			fmt.Sprintf("CLI %q count=%d vs HTTP %s %q count=%d",
				shape.ResultsField, cliCount, httpKey, peerField, httpCount))
	}
}

func jsonArrayFieldLen(raw []byte, field string) (int, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return 0, false
	}
	fieldRaw, ok := obj[field]
	if !ok {
		return 0, false
	}
	var items []json.RawMessage
	if err := json.Unmarshal(fieldRaw, &items); err != nil {
		return 0, false
	}
	return len(items), true
}
