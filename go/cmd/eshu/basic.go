// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
)

var (
	indexLookPath = exec.LookPath
	indexExec     = func(binary string, args []string, env []string) error { return syscall.Exec(binary, args, env) } // #nosec G204, G702 -- binary is resolved via LookPath from a fixed name, args are program-constructed argv elements, never a shell string
)

func init() {
	indexCmd := &cobra.Command{
		Use:   "index [path]",
		Short: "Index a local path into the code graph via eshu-bootstrap-index",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runIndex,
	}
	indexCmd.Flags().BoolP("force", "f", false, "Force re-index")
	indexCmd.Flags().String("discovery-report", "", "Write a discovery advisory JSON report to this path")
	rootCmd.AddCommand(indexCmd)
}

func runIndex(cmd *cobra.Command, args []string) error {
	path := "."
	if len(args) > 0 {
		path = args[0]
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}

	force, _ := cmd.Flags().GetBool("force")
	discoveryReport, _ := cmd.Flags().GetString("discovery-report")

	binary, err := indexLookPath("eshu-bootstrap-index")
	if err != nil {
		printError("eshu-bootstrap-index binary not found in PATH.")
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Install with: ./scripts/install-local-binaries.sh (or build with: cd go && go build -o bin/eshu-bootstrap-index ./cmd/bootstrap-index)")
		return fmt.Errorf("eshu-bootstrap-index not found")
	}

	cmdArgs := []string{"eshu-bootstrap-index", "--path", absPath}
	if force {
		cmdArgs = append(cmdArgs, "--force")
	}
	env := os.Environ()
	if strings.TrimSpace(discoveryReport) != "" {
		reportPath, err := filepath.Abs(discoveryReport)
		if err != nil {
			return fmt.Errorf("resolve discovery report path %q: %w", discoveryReport, err)
		}
		env = append(env, "ESHU_DISCOVERY_REPORT="+reportPath)
	}

	fmt.Printf("Indexing %s...\n", absPath)
	return indexExec(binary, cmdArgs, env)
}

// addRemoteFlags adds --service-url, --api-key, and --profile flags to a command.
func addRemoteFlags(cmd *cobra.Command) {
	cmd.Flags().String("service-url", "", "API service URL (overrides config)")
	cmd.Flags().String("api-key", "", "API key for authentication")
	cmd.Flags().String("profile", "", "Config profile name")
}

// apiClientFromCmd creates an APIClient from cobra command flags.
func apiClientFromCmd(cmd *cobra.Command) *APIClient {
	serviceURL, _ := cmd.Flags().GetString("service-url")
	apiKey, _ := cmd.Flags().GetString("api-key")
	profile, _ := cmd.Flags().GetString("profile")
	return NewAPIClient(serviceURL, apiKey, profile)
}
