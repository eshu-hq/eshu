// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
)

var globalDatabase string

var rootCmd = &cobra.Command{
	Use:     "eshu-admin",
	Short:   "Eshu -- code-to-cloud context graph",
	Version: buildinfo.AppVersion(),
	Long: `Eshu core administrative utility for repair and component extension operations.

User-facing query, discovery, onboarding, and analysis commands live in the
standalone eshu-cli repository (eshu-hq/eshu-cli).

Core administrative commands:
  eshu-admin status          -- Render the shared status report from Postgres
  eshu-admin facts ...       -- Fact work item administration and replay
  eshu-admin reindex         -- Force a full re-parse of indexed repositories
  eshu-admin component ...   -- Local component extension package & grant operations

The remaining operator commands (collector-failure, initial-credential,
nvd-baseline, reopen-setup, repository, reset-initial-credential, scope,
tuning-report) are listed below. Each also answers under the hidden
'eshu-admin admin ...' prefix for compatibility with older scripts.

Run 'eshu-admin help' to see all available commands.`,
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
