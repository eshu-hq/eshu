// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
)

var (
	globalDatabase string
	globalVisual   bool
)

var rootCmd = &cobra.Command{
	Use:     "eshu",
	Short:   "Eshu -- code-to-cloud context graph",
	Version: buildinfo.AppVersion(),
	Long: `Eshu core utility for administration, repair, component extensions, and local service supervision.

User-facing query, discovery, onboarding, and analysis commands live in the
standalone eshu-cli repository (eshu-hq/eshu-cli).

Core utility commands:
  eshu admin ...       -- Administrative and Postgres repair operations
  eshu component ...   -- Local component extension package & grant operations
  eshu graph ...       -- Local graph backend sidecar lifecycle
  eshu watch [path]    -- Watch a local workspace via the local-host supervisor
  eshu index [path]    -- Run local bootstrap indexing via eshu-bootstrap-index
  eshu mcp start       -- Start or attach the local MCP server
  eshu api start       -- Launch the HTTP API server delegate
  eshu serve start     -- Launch the combined service delegate

Run 'eshu help' to see all available commands.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if globalDatabase != "" {
			if err := os.Setenv("ESHU_RUNTIME_DB_TYPE", globalDatabase); err != nil {
				return err
			}
		}
		return nil
	},
}

func init() {
	rootCmd.PersistentFlags().StringVar(&globalDatabase, "database", "", "Temporarily override database backend")
	rootCmd.PersistentFlags().BoolVarP(&globalVisual, "visual", "V", false, "Show results as interactive graph visualization")
	rootCmd.Flags().BoolP("version", "v", false, "Show the installed application version")
	rootCmd.SetVersionTemplate("Eshu {{.Version}}\n")

	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(helpCmd)
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Show the installed application version",
	RunE: func(cmd *cobra.Command, args []string) error {
		return printVersion(cmd)
	},
}

func printVersion(cmd *cobra.Command) error {
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Eshu %s\n", buildinfo.AppVersion())
	return err
}

var helpCmd = &cobra.Command{
	Use:   "help",
	Short: "Show the main help message",
	RunE:  func(cmd *cobra.Command, args []string) error { return rootCmd.Help() },
}
