// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

const (
	// ProtocolV1 is the cross-repo wire protocol negotiated by `eshu local-host`.
	ProtocolV1 = "local-host/v1"
	// ProtocolV1Version is the integer wire version paired with ProtocolV1.
	ProtocolV1Version = 1

	sessionAPIBinaryName  = "eshu-api"
	sessionAPIBindAddress = "127.0.0.1"
	bootstrapIndexBinary  = "eshu-bootstrap-index"
)

var (
	sessionStartOwner      = startSessionOwner
	sessionStopChild       = StopChildProcess
	sessionReservePort     = reserveSessionLoopbackPort
	sessionWaitHTTP        = waitSessionHTTPReady
	sessionStartupTimeout  = 2 * time.Minute
	sessionPollInterval    = 200 * time.Millisecond
	bootstrapIndexLookPath = exec.LookPath
	bootstrapIndexRun      = runBootstrapIndexCommand
)

// HandshakeRecord is the compact single-line JSON response written to stdout by
// `eshu local-host handshake --protocol local-host/v1`.
type HandshakeRecord struct {
	Protocol string   `json:"protocol"`
	Version  int      `json:"version"`
	Commands []string `json:"commands"`
}

// SessionDiscoveryRecord is the redacted single-line JSON discovery record
// written to stdout by `eshu local-host session`. It intentionally omits
// Postgres DSNs, graph credentials, passwords, tokens, and raw child env vars.
type SessionDiscoveryRecord struct {
	Protocol      string `json:"protocol"`
	Version       int    `json:"version"`
	WorkspaceRoot string `json:"workspace_root"`
	WorkspaceID   string `json:"workspace_id"`
	APIURL        string `json:"api_url"`
	Attached      bool   `json:"attached"`
	Profile       string `json:"profile"`
	GraphBackend  string `json:"graph_backend"`
}

// SessionOptions configures one `eshu local-host session` run.
type SessionOptions struct {
	Protocol      string
	Profile       string
	WorkspaceRoot string
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
}

// BootstrapIndexOptions configures one `eshu local-host bootstrap-index` run.
type BootstrapIndexOptions struct {
	Protocol      string
	WorkspaceRoot string
	BootstrapArgs []string
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
}

// ValidateProtocol checks that protocol is the supported local-host/v1 value.
func ValidateProtocol(protocol string) error {
	trimmed := strings.TrimSpace(protocol)
	if trimmed != ProtocolV1 {
		return fmt.Errorf("unsupported local-host protocol %q; expected %q", trimmed, ProtocolV1)
	}
	return nil
}

// WriteHandshake validates protocol and emits one compact JSON line announcing
// the supported local-host/v1 commands to out.
func WriteHandshake(protocol string, out io.Writer) error {
	if err := ValidateProtocol(protocol); err != nil {
		return err
	}
	return writeCompactJSONLine(out, HandshakeRecord{
		Protocol: ProtocolV1,
		Version:  ProtocolV1Version,
		Commands: []string{"handshake", "session", "bootstrap-index"},
	})
}

// RunSession implements `eshu local-host session --protocol local-host/v1`:
// attaches to an existing healthy local workspace owner or starts one, checks
// profile and Neo4j backend compatibility, launches a one-shot loopback
// `eshu-api` with owner-derived ChildEnv, writes one redacted JSON discovery
// line to opts.Stdout, and blocks until ctx cancellation or opts.Stdin EOF.
// On exit or error after spawning, it stops `eshu-api` and stops the owner
// ONLY if this session started it.
func RunSession(ctx context.Context, opts SessionOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateProtocol(opts.Protocol); err != nil {
		return err
	}
	if opts.Stdout == nil {
		return errors.New("local-host session requires a stdout writer")
	}
	requestedProfile, err := resolveSessionProfile(opts.Profile)
	if err != nil {
		return err
	}
	layout, err := BuildLayout(opts.WorkspaceRoot)
	if err != nil {
		return err
	}

	record, runtimeConfig, attached, err := attachHealthyOwner(layout)
	if err != nil {
		return err
	}

	var ownerCmd *exec.Cmd
	if !attached {
		stderr := writerOrDiscard(opts.Stderr)
		_, _ = fmt.Fprintf(stderr, "Starting local Eshu service for %s...\n", layout.WorkspaceRoot)
		_, _ = fmt.Fprintf(stderr, "Child service logs: %s\n", layout.LogsDir)
		ownerCmd, err = sessionStartOwner(ctx, layout, requestedProfile, stderr)
		if err != nil {
			return err
		}
		record, runtimeConfig, err = waitForSessionOwner(ctx, layout, sessionStartupTimeout)
		if err != nil {
			return errors.Join(err, stopSessionChildren(nil, ownerCmd))
		}
	}

	if err := validateSessionRuntime(requestedProfile, runtimeConfig); err != nil {
		return errors.Join(err, stopSessionChildren(nil, ownerCmd))
	}

	apiPort, err := sessionReservePort()
	if err != nil {
		return errors.Join(err, stopSessionChildren(nil, ownerCmd))
	}
	apiAddr := net.JoinHostPort(sessionAPIBindAddress, strconv.Itoa(apiPort))
	dsn := eshulocal.PostgresDSN(sessionAPIBindAddress, record.PostgresPort)
	// Force file logs so terminal log settings cannot leak into stdout JSON or stdin EOF.
	apiEnv := ChildEnv(dsn, runtimeConfig, ManagedGraphFromRecord(record), ChildOverrides(layout, map[string]string{LogModeEnv: LogModeFile}, os.Getenv))
	apiCmd, err := StartChildProcess(sessionAPIBinaryName, []string{sessionAPIBinaryName, "-addr=" + apiAddr}, apiEnv)
	if err != nil {
		return errors.Join(err, stopSessionChildren(nil, ownerCmd))
	}

	apiURL := "http://" + apiAddr
	if err := sessionWaitHTTP(ctx, apiURL+"/health", sessionStartupTimeout); err != nil {
		return errors.Join(err, stopSessionChildren(apiCmd, ownerCmd))
	}

	discovery := SessionDiscoveryRecord{
		Protocol:      ProtocolV1,
		Version:       ProtocolV1Version,
		WorkspaceRoot: layout.WorkspaceRoot,
		WorkspaceID:   layout.WorkspaceID,
		APIURL:        apiURL,
		Attached:      attached,
		Profile:       string(runtimeConfig.Profile),
		GraphBackend:  string(runtimeConfig.GraphBackend),
	}
	if err := writeCompactJSONLine(opts.Stdout, discovery); err != nil {
		return errors.Join(err, stopSessionChildren(apiCmd, ownerCmd))
	}

	waitForSessionShutdown(ctx, opts.Stdin)
	return stopSessionChildren(apiCmd, ownerCmd)
}

// RunBootstrapIndex implements `eshu local-host bootstrap-index`: attaches
// fail-closed to a healthy running local owner, builds ChildEnv inside core,
// runs `eshu-bootstrap-index` from PATH with forwarded args, streams stdio
// directly, and propagates the child exit status.
func RunBootstrapIndex(ctx context.Context, opts BootstrapIndexOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ValidateProtocol(opts.Protocol); err != nil {
		return err
	}
	layout, err := BuildLayout(opts.WorkspaceRoot)
	if err != nil {
		return err
	}
	record, runtimeConfig, attached, err := attachHealthyOwner(layout)
	if err != nil {
		return err
	}
	if !attached {
		return fmt.Errorf("no running healthy local Eshu service owner for workspace %q; start a local-host session or owner first", layout.WorkspaceRoot)
	}
	binary, err := bootstrapIndexLookPath(bootstrapIndexBinary)
	if err != nil {
		return fmt.Errorf("%s binary not found in PATH: %w", bootstrapIndexBinary, err)
	}
	dsn := eshulocal.PostgresDSN(sessionAPIBindAddress, record.PostgresPort)
	env := ChildEnv(dsn, runtimeConfig, ManagedGraphFromRecord(record), ChildOverrides(layout, map[string]string{}, os.Getenv))
	return bootstrapIndexRun(ctx, binary, opts.BootstrapArgs, env, opts.Stdin, opts.Stdout, opts.Stderr)
}

func resolveSessionProfile(raw string) (querycontract.QueryProfile, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return querycontract.ProfileLocalAuthoritative, nil
	}
	profile, err := querycontract.ParseQueryProfile(trimmed)
	if err != nil {
		return "", fmt.Errorf("parse --profile: %w", err)
	}
	switch profile {
	case querycontract.ProfileLocalAuthoritative, querycontract.ProfileLocalLightweight:
		return profile, nil
	default:
		return "", fmt.Errorf("local-host session supports only %q or %q profiles, got %q", querycontract.ProfileLocalAuthoritative, querycontract.ProfileLocalLightweight, profile)
	}
}

func validateSessionRuntime(requestedProfile querycontract.QueryProfile, runtimeConfig RuntimeConfig) error {
	if runtimeConfig.Profile != requestedProfile {
		return fmt.Errorf("local-host session requires profile %q; running local Eshu service profile is %q", requestedProfile, runtimeConfig.Profile)
	}
	if runtimeConfig.GraphBackend != querycontract.GraphBackendNeo4j {
		return fmt.Errorf("local-host session requires ESHU_GRAPH_BACKEND=%s (%s), got backend %q with profile %q", querycontract.GraphBackendNeo4j, sessionAPIBinaryName, runtimeConfig.GraphBackend, runtimeConfig.Profile)
	}
	return nil
}

func attachHealthyOwner(layout eshulocal.Layout) (eshulocal.OwnerRecord, RuntimeConfig, bool, error) {
	record, err := ReadOwnerRecord(layout.OwnerRecordPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, nil
		}
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, err
	}
	if record.WorkspaceID != "" && record.WorkspaceID != layout.WorkspaceID {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, fmt.Errorf("owner record workspace %q does not match requested workspace %q", record.WorkspaceID, layout.WorkspaceID)
	}
	if !ProcessAlive(record.PID) {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, nil
	}
	if !SocketHealthy(record.PostgresSocketPath) {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, fmt.Errorf("local Eshu service owner for workspace %q has an unhealthy Postgres socket", layout.WorkspaceRoot)
	}
	if record.PostgresPort <= 0 {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, fmt.Errorf("owner record for workspace %q missing postgres_port", layout.WorkspaceRoot)
	}
	runtimeConfig, err := RuntimeConfigFromOwnerRecord(record)
	if err != nil {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, err
	}
	if runtimeConfig.Profile == querycontract.ProfileLocalAuthoritative && !GraphHealthy(record) {
		return eshulocal.OwnerRecord{}, RuntimeConfig{}, false, fmt.Errorf("local Eshu service owner for workspace %q has an unhealthy graph backend", layout.WorkspaceRoot)
	}
	return record, runtimeConfig, true, nil
}

func waitForSessionOwner(ctx context.Context, layout eshulocal.Layout, timeout time.Duration) (eshulocal.OwnerRecord, RuntimeConfig, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(sessionPollInterval)
	defer ticker.Stop()

	for {
		record, runtimeConfig, attached, err := attachHealthyOwner(layout)
		if err != nil {
			return eshulocal.OwnerRecord{}, RuntimeConfig{}, err
		}
		if attached {
			return record, runtimeConfig, nil
		}
		select {
		case <-waitCtx.Done():
			return eshulocal.OwnerRecord{}, RuntimeConfig{}, fmt.Errorf("wait for local Eshu service owner timed out after %s; see %s: %w", timeout, layout.LogsDir, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func buildSessionOwnerEnv(baseEnv []string, layout eshulocal.Layout, profile querycontract.QueryProfile) []string {
	overrides := map[string]string{
		"ESHU_QUERY_PROFILE": string(profile),
		ProgressModeEnv:      ProgressModeQuiet,
		LogModeEnv:           LogModeFile,
		LogDirEnv:            layout.LogsDir,
	}
	if strings.TrimSpace(lastEnvValue(baseEnv, "ESHU_GRAPH_BACKEND")) == "" {
		overrides["ESHU_GRAPH_BACKEND"] = string(querycontract.GraphBackendNeo4j)
	}
	return procexec.MergeEnvironment(baseEnv, overrides)
}

func startSessionOwner(ctx context.Context, layout eshulocal.Layout, profile querycontract.QueryProfile, stderr io.Writer) (*exec.Cmd, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	binary, err := procexec.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve eshu executable: %w", err)
	}
	args := []string{procexec.CleanExecutableArg0(binary), "local-host", "watch", layout.WorkspaceRoot}
	cmd := exec.Command(binary, args[1:]...) // #nosec G204 -- binary is the current process path from os.Executable(); args are program-constructed literals
	cmd.Args = args
	cmd.Env = buildSessionOwnerEnv(procexec.Environ(), layout, profile)
	cmd.Stdout = writerOrDiscard(stderr)
	cmd.Stderr = writerOrDiscard(stderr)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start local-host watch owner: %w", err)
	}
	return cmd, nil
}

func stopSessionChildren(apiCmd, ownerCmd *exec.Cmd) error {
	var err error
	if apiCmd != nil {
		err = errors.Join(err, sessionStopChild(apiCmd, ShutdownTimeout))
	}
	if ownerCmd != nil {
		err = errors.Join(err, sessionStopChild(ownerCmd, ShutdownTimeout))
	}
	return err
}

func waitForSessionShutdown(ctx context.Context, stdin io.Reader) {
	stdinClosed := make(chan struct{})
	if stdin != nil {
		go func() {
			defer close(stdinClosed)
			var buf [64]byte
			for {
				if _, err := stdin.Read(buf[:]); err != nil {
					return
				}
			}
		}()
	}
	select {
	case <-ctx.Done():
	case <-stdinClosed:
	}
}

func reserveSessionLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(sessionAPIBindAddress, "0"))
	if err != nil {
		return 0, fmt.Errorf("reserve local-host session API port: %w", err)
	}
	defer func() { _ = listener.Close() }()

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("reserve local-host session API port: invalid tcp address %T", listener.Addr())
	}
	return addr.Port, nil
}

func waitSessionHTTPReady(ctx context.Context, url string, timeout time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := &http.Client{Timeout: GraphHealthTimeout}
	ticker := time.NewTicker(sessionPollInterval)
	defer ticker.Stop()

	for {
		req, err := http.NewRequestWithContext(waitCtx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("wait for local-host session %s %s timed out after %s: %w", sessionAPIBinaryName, url, timeout, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func runBootstrapIndexCommand(ctx context.Context, binary string, args []string, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, binary, args...) // #nosec G204 -- binary is resolved via LookPath from fixed name "eshu-bootstrap-index"; args are forwarded CLI arguments
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = writerOrDiscard(stdout)
	cmd.Stderr = writerOrDiscard(stderr)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %s: %w", bootstrapIndexBinary, err)
	}
	return nil
}

func writeCompactJSONLine(out io.Writer, value any) error {
	if out == nil {
		return errors.New("stdout writer is required")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode local-host/v1 JSON record: %w", err)
	}
	if _, err := out.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write local-host/v1 JSON record: %w", err)
	}
	return nil
}

func lastEnvValue(env []string, key string) string {
	prefix := key + "="
	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			value = strings.TrimPrefix(entry, prefix)
		}
	}
	return value
}
