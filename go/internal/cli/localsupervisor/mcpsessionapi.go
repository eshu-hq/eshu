// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

// startMCPSessionAPI spawns one session eshu-api satellite on a reserved
// loopback port against Neo4j and waits for it to answer /health.
func startMCPSessionAPI(ctx context.Context, dsn string, runtimeConfig RuntimeConfig, graph *ManagedGraph, layout eshulocal.Layout) (*exec.Cmd, string, string, error) {
	apiPort, err := mcpSessionReservePort()
	if err != nil {
		return nil, "", "", err
	}
	apiAddr := net.JoinHostPort(mcpSessionAPIBindAddress, strconv.Itoa(apiPort))
	apiEnv := ChildEnv(dsn, runtimeConfig, graph, ChildOverrides(layout, map[string]string{}, os.Getenv))
	apiCmd, err := StartChildProcess("eshu-api", []string{"eshu-api", "-addr=" + apiAddr}, apiEnv)
	if err != nil {
		return nil, "", "", err
	}
	baseURL := "http://" + apiAddr
	if err := mcpSessionWaitHTTP(ctx, baseURL+"/health", mcpSessionStartupTimeout); err != nil {
		_ = StopChildProcess(apiCmd, ShutdownTimeout)
		return nil, "", "", err
	}
	return apiCmd, "eshu-api", baseURL, nil
}
