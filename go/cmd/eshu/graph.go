// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"os"
	"strings"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/localsupervisor"
	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	"github.com/spf13/cobra"
)

func init() {
	graphCmd := &cobra.Command{
		Use:   "graph",
		Short: "Local graph backend operations",
	}
	rootCmd.AddCommand(graphCmd)

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show local graph backend status for the current workspace",
		RunE:  runGraphStatus,
	}
	statusCmd.Flags().String("workspace-root", "", "Explicit workspace root for local graph status")
	graphCmd.AddCommand(statusCmd)

	graphStartCmd := &cobra.Command{
		Use:   "start",
		Short: "Start the local Eshu service (fails closed for managed Neo4j)",
		Long: strings.TrimSpace(`
Managed local graph startup is not supported for Neo4j.

Run an external Neo4j instance (for example via Docker Compose) or start a
Postgres-only local owner with "eshu mcp start --profile local_lightweight".
`),
		RunE: runGraphStart,
	}
	graphStartCmd.Flags().String("workspace-root", "", "Explicit workspace root for local graph start")
	graphStartCmd.Flags().String("progress", localsupervisor.ProgressModeAuto, "Progress output mode: auto, plain, or quiet")
	graphStartCmd.Flags().String("logs", localsupervisor.LogModeFile, "Child service log output mode: file, terminal, or quiet")
	graphStartCmd.Flags().Bool("verbose", false, "Show child service logs in the terminal")
	graphCmd.AddCommand(graphStartCmd)
	graphStopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the local graph backend sidecar",
		RunE:  runGraphStop,
	}
	graphStopCmd.Flags().String("workspace-root", "", "Explicit workspace root for local graph stop")
	graphCmd.AddCommand(graphStopCmd)
	graphLogsCmd := &cobra.Command{
		Use:   "logs",
		Short: "Show local graph backend logs",
		RunE:  runGraphLogs,
	}
	graphLogsCmd.Flags().String("workspace-root", "", "Explicit workspace root for local graph logs")
	graphCmd.AddCommand(graphLogsCmd)
}

func runGraphStatus(cmd *cobra.Command, args []string) error {
	layout, err := graphLayoutFromCommand(cmd)
	if err != nil {
		return err
	}

	status, err := localsupervisor.StatusForLayout(layout)
	if err != nil {
		return err
	}
	printJSON(status)
	return nil
}

func runGraphLogs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu graph logs accepts flags only, got %d argument(s)", len(args))
	}
	layout, err := graphLayoutFromCommand(cmd)
	if err != nil {
		return err
	}
	return localsupervisor.LogsForLayout(layout, os.Stdout)
}

func runGraphStart(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu graph start accepts flags only, got %d argument(s)", len(args))
	}
	layout, err := graphLayoutFromCommand(cmd)
	if err != nil {
		return err
	}
	progressMode, err := cmd.Flags().GetString("progress")
	if err != nil {
		return err
	}
	progressMode = strings.TrimSpace(progressMode)
	if err := localsupervisor.ValidateProgressMode(progressMode); err != nil {
		return err
	}
	logMode, err := cmd.Flags().GetString("logs")
	if err != nil {
		return err
	}
	logMode = strings.TrimSpace(logMode)
	if verbose, err := cmd.Flags().GetBool("verbose"); err != nil {
		return err
	} else if verbose {
		logMode = localsupervisor.LogModeTerminal
	}
	if err := localsupervisor.ValidateLogMode(logMode); err != nil {
		return err
	}
	binary, err := procexec.Executable()
	if err != nil {
		return fmt.Errorf("resolve eshu executable: %w", err)
	}
	env := procexec.MergeEnvironment(procexec.Environ(), map[string]string{
		"ESHU_QUERY_PROFILE":            string(querycontract.ProfileLocalAuthoritative),
		"ESHU_GRAPH_BACKEND":            string(querycontract.GraphBackendNeo4j),
		localsupervisor.ProgressModeEnv: progressMode,
		localsupervisor.LogModeEnv:      logMode,
		localsupervisor.LogDirEnv:       layout.LogsDir,
	})
	fmt.Fprintf(os.Stderr, "Starting local Eshu service for %s...\n", layout.WorkspaceRoot)
	if logMode == localsupervisor.LogModeFile {
		fmt.Fprintf(os.Stderr, "Child service logs: %s\n", layout.LogsDir)
	}
	return procexec.Exec(binary, []string{procexec.CleanExecutableArg0(binary), "local-host", "watch", layout.WorkspaceRoot}, env)
}

func runGraphStop(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu graph stop accepts flags only, got %d argument(s)", len(args))
	}
	layout, err := graphLayoutFromCommand(cmd)
	if err != nil {
		return err
	}
	return localsupervisor.StopForLayout(layout)
}

// graphLayoutFromCommand reads the --workspace-root flag and hands it to the
// supervisor, which owns workspace resolution.
func graphLayoutFromCommand(cmd *cobra.Command) (eshulocal.Layout, error) {
	explicitRoot, err := cmd.Flags().GetString("workspace-root")
	if err != nil {
		return eshulocal.Layout{}, err
	}
	return localsupervisor.LayoutForWorkspaceRoot(explicitRoot)
}
