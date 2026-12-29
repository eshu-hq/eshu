// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
)

// cliContractRecordRel is the #8874/#9671 CLI-contract record, relative to
// the repository root. It records the core<->CLI compatibility matrix,
// credential handling, demo asset split, retained local-host boundary, and
// install filesystem/fail-closed source policy after the Wave 2A cutover.
//
// The record lives in testdata beside this test (#10978: no gate may
// require a committed input under docs/internal/evidence/). The path
// lives in a package-level constant, and the reader resolves it through
// filepath.Join with the runtime.Caller repo root, because the lockstep
// discovery scanner only classifies that shape as a test read: the record
// must stay in specs/ci-docs-lockstep-paths.txt so a docs-only edit still
// runs this test.
const cliContractRecordRel = "go/cmd/eshu-admin/testdata/8874-eshu-cli-contract.md"

// cliContractRecordMustName lists strings the contract record must contain:
// the destination repository and issue anchors, the census PR it builds
// on, the migration stage, the credential surfaces, the demo seam, the
// retained entrypoint, and the explicit NOT_CHECKED tail.
var cliContractRecordMustName = []string{
	"eshu-cli",
	"eshu-deploy",
	"#8874",
	"#9361",
	"#9671",
	"cutover-complete",
	"NOT_CHECKED",
	"## Compatibility matrix",
	"Oldest",
	"Newest",
	"ESHU_API_KEY",
	"ESHU_MCP_TOKEN",
	"ESHU_COMPONENT_CORE_VERSION",
	"ESHU_DEMO_COMPOSE_FILE",
	"docker-compose.demo.yaml",
	"specs/demo-first-answers.v1.yaml",
	"eshu-demo",
	"local-host",
	"buildinfo.AppVersion()",
	"traceExitCode",
}

// cliContractRepoRoot resolves the repository root from this test file's
// own path. cmd/eshu-admin is package main so it cannot import the deploy
// package's helper; this is the same four-level climb that helper uses.
func cliContractRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// file is go/cmd/eshu-admin/cli_extraction_contract_test.go.
	root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(file))))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		return filepath.Dir(root)
	}
	return root
}

func readCLIContractRecord(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(cliContractRepoRoot(t), cliContractRecordRel))
	if err != nil {
		t.Fatalf("read contract record %s: %v", cliContractRecordRel, err)
	}
	return string(body)
}

func TestCLIContractRecordNamesAnchors(t *testing.T) {
	t.Parallel()
	text := readCLIContractRecord(t)
	for _, want := range cliContractRecordMustName {
		if !strings.Contains(text, want) {
			t.Errorf("contract record %s does not name %q", cliContractRecordRel, want)
		}
	}
	if strings.Contains(text, "holds a README only") {
		t.Errorf("contract record %s still claims eshu-cli holds a README only; destination is populated and cut over (#11314/#9671)", cliContractRecordRel)
	}
}

// TestCLIContractPinsWireParity binds the record's wire figures to the
// tree: the envelope MIME the CLI negotiates and the shared exit-code
// table retained in contract.go.
func TestCLIContractPinsWireParity(t *testing.T) {
	t.Parallel()
	text := readCLIContractRecord(t)
	if !strings.Contains(text, fmt.Sprintf("`%s`", eshuEnvelopeMIMEType)) {
		t.Errorf("contract record %s does not pin envelope MIME %q", cliContractRecordRel, eshuEnvelopeMIMEType)
	}
	for code, want := range map[string]int{
		"ambiguous":              3,
		"index_building":         4,
		"stale":                  4,
		"capability_degraded":    5,
		"partial":                5,
		"unsupported_capability": 6,
		"invalid_argument":       2,
		"not_found":              2,
		"scope_not_found":        2,
		"something_else":         1,
	} {
		if got := traceExitCode(code); got != want {
			t.Errorf("traceExitCode(%q) = %d, want %d", code, got, want)
		}
	}
}

// TestCLIContractSendsBearerCredential drives the real APIClient against a
// real server and proves the credential handling the record describes: the
// API key travels as a Bearer [REDACTED] header, and the envelope MIME goes
// out on the Accept header that negotiates the canonical envelope.
func TestCLIContractSendsBearerCredential(t *testing.T) {
	t.Parallel()

	var gotAuth, gotAccept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := &APIClient{BaseURL: server.URL, APIKey: "probe-key", HTTPClient: server.Client()}
	if err := client.GetEnvelope("/api/v0/health", nil); err != nil {
		t.Fatalf("client.GetEnvelope() error = %v", err)
	}
	if want := "Bearer probe-key"; gotAuth != want {
		t.Errorf("Authorization header = %q, want %q", gotAuth, want)
	}
	if gotAccept != eshuEnvelopeMIMEType {
		t.Errorf("Accept header = %q, want envelope MIME %q", gotAccept, eshuEnvelopeMIMEType)
	}
}

// TestCLIContractLocalRuntimeExcised pins the Wave 2 pure-Go core excision:
// the hidden local-host entrypoint and the local runtime launchers it served
// (local, graph, watch, index, mcp, api, serve) are gone from the core
// binary with the embedded local graph, embedded Postgres, and local
// supervisor they drove. Re-adding any of them fails closed here.
func TestCLIContractLocalRuntimeExcised(t *testing.T) {
	lockCommandTree(t)

	registered := map[string]bool{}
	for _, cmd := range rootCmd.Commands() {
		registered[cmd.Name()] = true
	}
	for _, gone := range []string{"local-host", "local", "graph", "watch", "w", "index", "mcp", "api", "serve"} {
		if registered[gone] {
			t.Errorf("excised local-runtime command %q is registered in eshu-admin; the local runtime was removed in the Wave 2 pure-Go core excision", gone)
		}
	}
}

// TestCLIContractPinsVersionReporting pins the version basis: the CLI reports
// buildinfo.AppVersion(), so a same-tree CLI and core build always report a
// non-empty version.
func TestCLIContractPinsVersionReporting(t *testing.T) {
	t.Parallel()
	if got := buildinfo.AppVersion(); got == "" {
		t.Error("buildinfo.AppVersion() is empty, want a non-empty version basis")
	}
}
