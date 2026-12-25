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
	"github.com/eshu-hq/eshu/go/internal/cli/graphinstall"
	"github.com/spf13/cobra"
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
const cliContractRecordRel = "go/cmd/eshu/testdata/8874-eshu-cli-contract.md"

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
// own path. cmd/eshu is package main so it cannot import the deploy
// package's helper; this is the same four-level climb that helper uses.
func cliContractRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// file is go/cmd/eshu/cli_extraction_contract_test.go.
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

// TestCLIContractKeepsLocalHostInternal pins the hidden local-host entrypoint
// boundary: local-host stays hidden with the retained watch and mcp-stdio
// re-exec targets plus the versioned local-host/v1 protocol subcommands
// (handshake, session, bootstrap-index), and the contract record names the
// local-host/v1 protocol seam.
func TestCLIContractKeepsLocalHostInternal(t *testing.T) {
	lockCommandTree(t)

	localHost, _, err := rootCmd.Find([]string{"local-host"})
	if err != nil {
		t.Fatalf("rootCmd.Find(local-host) error = %v", err)
	}
	if localHost == nil || localHost.Name() != "local-host" {
		t.Fatalf("local-host command not found in the cobra tree")
	}
	if !localHost.Hidden {
		t.Error("local-host Hidden = false, want true: the re-exec target is never user-typed")
	}
	subByName := map[string]*cobra.Command{}
	var names []string
	for _, sub := range localHost.Commands() {
		names = append(names, sub.Name())
		subByName[sub.Name()] = sub
	}
	for _, want := range []string{"watch", "mcp-stdio", "handshake", "session", "bootstrap-index"} {
		sub, ok := subByName[want]
		if !ok {
			t.Errorf("local-host subcommands = %v, want %q among them", names, want)
			continue
		}
		if !sub.Hidden {
			t.Errorf("local-host %s Hidden = false, want true", want)
		}
	}

	text := readCLIContractRecord(t)
	for _, want := range []string{"local-host/v1", "handshake", "session", "bootstrap-index"} {
		if !strings.Contains(text, want) {
			t.Errorf("contract record %s does not pin local-host/v1 figure %q", cliContractRecordRel, want)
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

// TestCLIContractRecordsInstallFilesystemSeam pins the install extraction
// conditions for `install nornicdb`: the managed-home path, binary name,
// manifest path, and the caller-supplied version-reader boundary so
// `eshu-cli` and core verify binaries against the same home.
func TestCLIContractRecordsInstallFilesystemSeam(t *testing.T) {
	t.Parallel()
	text := readCLIContractRecord(t)
	for _, want := range []string{
		"## Install filesystem and source contract",
		"`nornicdb-headless`",
		"`<home>/bin/nornicdb-headless`",
		"`<home>/graph-backends/nornicdb/manifest.json`",
		"`ESHU_HOME`",
		"`VersionReader`",
		"`ReadGraphVersion`",
		"`<binary> version`",
		"#8871",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("contract record %s does not pin install figure %s", cliContractRecordRel, want)
		}
	}
}

// TestCLIContractPinsInstallFailClosedPolicy pins the fail-closed source
// policy: remote HTTP/HTTPS sources require --sha256, and --full with --from
// is rejected. The record names the exact guard strings, and this test drives
// the real guards so a silent fail-open regression fails here. The remote
// drive fails in normalizeInstallSHA256 before any materialize, download, or
// filesystem write.
func TestCLIContractPinsInstallFailClosedPolicy(t *testing.T) {
	t.Parallel()
	text := readCLIContractRecord(t)
	for _, want := range []string{
		"`--sha256`",
		"--full is reserved",
		"remote nornicdb sources require --sha256",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("contract record %s does not pin fail-closed policy %s", cliContractRecordRel, want)
		}
	}

	fullWithSource := &cobra.Command{}
	fullWithSource.Flags().String("from", "/tmp/nornicdb-headless", "")
	fullWithSource.Flags().String("sha256", "", "")
	fullWithSource.Flags().Bool("force", false, "")
	fullWithSource.Flags().Bool("full", true, "")
	if err := runInstallNornicDB(fullWithSource, nil); err == nil ||
		!strings.Contains(err.Error(), "--full is reserved for future no-argument release installs") {
		t.Fatalf("runInstallNornicDB(--full with --from) error = %v, want the reserved-flag rejection", err)
	}

	if _, err := graphinstall.Install(graphinstall.Options{}); err == nil ||
		!strings.Contains(err.Error(), "ReadVersion") {
		t.Fatalf("graphinstall.Install(nil ReadVersion) error = %v, want the missing-VersionReader rejection", err)
	}
	if _, err := graphinstall.ManagedBinaryIfPresent(nil); err == nil ||
		!strings.Contains(err.Error(), "VersionReader") {
		t.Fatalf("graphinstall.ManagedBinaryIfPresent(nil) error = %v, want the missing-VersionReader rejection", err)
	}

	remoteWithoutSHA := &cobra.Command{}
	remoteWithoutSHA.Flags().String("from", "https://example.invalid/releases/nornicdb-headless", "")
	remoteWithoutSHA.Flags().String("sha256", "", "")
	remoteWithoutSHA.Flags().Bool("force", false, "")
	remoteWithoutSHA.Flags().Bool("full", false, "")
	if err := runInstallNornicDB(remoteWithoutSHA, nil); err == nil ||
		!strings.Contains(err.Error(), "remote nornicdb sources require --sha256") {
		t.Fatalf("runInstallNornicDB(remote https without --sha256) error = %v, want the remote-source checksum rejection", err)
	}
}
