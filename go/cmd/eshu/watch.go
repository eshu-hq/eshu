// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func init() {
	watchCmd := &cobra.Command{
		Use:   "watch [path]",
		Short: "Watch a local path for changes and update the graph",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runWatch,
	}
	watchCmd.Flags().String("scope", "auto", "Watch scope: auto, repo, or workspace")
	watchCmd.Flags().String("workspace-root", "", "Explicit workspace root for the local Eshu service")
	rootCmd.AddCommand(watchCmd)

	watchShortcutCmd := &cobra.Command{
		Use:   "w [path]",
		Short: "Shortcut for 'eshu watch'",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runWatch,
	}
	watchShortcutCmd.Flags().String("scope", "auto", "Watch scope: auto, repo, or workspace")
	watchShortcutCmd.Flags().String("workspace-root", "", "Explicit workspace root for the local Eshu service")
	rootCmd.AddCommand(watchShortcutCmd)
}

// runWatch resolves the workspace root for a local path and hands off to the
// retained core local-host entrypoint.
func runWatch(cmd *cobra.Command, args []string) error {
	path := "."
	if len(args) > 0 {
		path = args[0]
	}

	explicitRoot, err := cmd.Flags().GetString("workspace-root")
	if err != nil {
		return err
	}
	workspaceRoot, err := eshulocal.ResolveWorkspaceRoot(path, explicitRoot)
	if err != nil {
		return err
	}

	binary, err := procexec.Executable()
	if err != nil {
		printError("eshu executable not found.")
		return fmt.Errorf("eshu executable not found")
	}

	fmt.Printf("Watching %s for changes...\n", workspaceRoot)
	return procexec.Exec(binary, []string{procexec.CleanExecutableArg0(binary), "local-host", "watch", workspaceRoot}, procexec.Environ())
}
