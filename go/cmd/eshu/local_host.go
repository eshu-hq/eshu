// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/localsupervisor"
)

// The `local-host` subtree is hidden: `eshu graph start`, `eshu watch`, and
// `eshu mcp start` re-exec into `watch` / `mcp-stdio`, and external CLI hosts
// (such as `eshu-cli`) negotiate the `local-host/v1` protocol through
// `handshake`, `session`, and `bootstrap-index`. No operator is meant to type
// it. The supervisor itself lives in internal/cli/localsupervisor; this file is
// only the cobra registration, flag reading, and signal handling that RunE owns.
func init() {
	localHostCmd := &cobra.Command{
		Use:    "local-host",
		Hidden: true,
		Short:  "Internal local lightweight host supervisor",
	}

	watchCmd := &cobra.Command{
		Use:    "watch <workspace-root>",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE:   runLocalHostWatch,
	}
	mcpStdioCmd := &cobra.Command{
		Use:    "mcp-stdio <workspace-root>",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE:   runLocalHostMCPStdio,
	}
	handshakeCmd := &cobra.Command{
		Use:    "handshake",
		Args:   cobra.NoArgs,
		Hidden: true,
		Short:  "Negotiate the local-host/v1 wire protocol",
		RunE:   runLocalHostHandshake,
	}
	handshakeCmd.Flags().String("protocol", "", "Local-host wire protocol (must be local-host/v1)")

	sessionCmd := &cobra.Command{
		Use:    "session <workspace-root>",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		Short:  "Attach or start a local workspace owner and expose a one-shot loopback API session",
		RunE:   runLocalHostSession,
	}
	sessionCmd.Flags().String("protocol", "", "Local-host wire protocol (must be local-host/v1)")
	sessionCmd.Flags().String("profile", string(querycontract.ProfileLocalAuthoritative), "Expected local owner query profile")

	bootstrapIndexCmd := &cobra.Command{
		Use:    "bootstrap-index <workspace-root> [-- <bootstrap-args...>]",
		Args:   cobra.MinimumNArgs(1),
		Hidden: true,
		Short:  "Run eshu-bootstrap-index against the active local workspace owner",
		RunE:   runLocalHostBootstrapIndex,
	}
	bootstrapIndexCmd.Flags().String("protocol", "", "Local-host wire protocol (must be local-host/v1)")

	localHostCmd.AddCommand(watchCmd, mcpStdioCmd, handshakeCmd, sessionCmd, bootstrapIndexCmd)
	rootCmd.AddCommand(localHostCmd)
}

func runLocalHostWatch(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(localHostBaseContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return localsupervisor.RunOwnedHost(ctx, os.Stderr, args[0], localsupervisor.ModeWatch)
}

func runLocalHostMCPStdio(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(localHostBaseContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()

	layout, err := localsupervisor.BuildLayout(args[0])
	if err != nil {
		return err
	}
	if attached, err := localsupervisor.RunAttachedMCPStdio(ctx, layout); attached || err != nil {
		return err
	}
	return localsupervisor.RunOwnedHostWithLayout(ctx, os.Stderr, layout, localsupervisor.ModeMCPStdio)
}

func runLocalHostHandshake(cmd *cobra.Command, _ []string) error {
	protocol, err := cmd.Flags().GetString("protocol")
	if err != nil {
		return err
	}
	return localsupervisor.WriteHandshake(protocol, cmd.OutOrStdout())
}

func runLocalHostSession(cmd *cobra.Command, args []string) error {
	protocol, err := cmd.Flags().GetString("protocol")
	if err != nil {
		return err
	}
	profile, err := cmd.Flags().GetString("profile")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(localHostBaseContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return localsupervisor.RunSession(ctx, localsupervisor.SessionOptions{
		Protocol:      protocol,
		Profile:       profile,
		WorkspaceRoot: args[0],
		Stdin:         cmd.InOrStdin(),
		Stdout:        cmd.OutOrStdout(),
		Stderr:        cmd.ErrOrStderr(),
	})
}

func runLocalHostBootstrapIndex(cmd *cobra.Command, args []string) error {
	protocol, err := cmd.Flags().GetString("protocol")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(localHostBaseContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return localsupervisor.RunBootstrapIndex(ctx, localsupervisor.BootstrapIndexOptions{
		Protocol:      protocol,
		WorkspaceRoot: args[0],
		BootstrapArgs: args[1:],
		Stdin:         cmd.InOrStdin(),
		Stdout:        cmd.OutOrStdout(),
		Stderr:        cmd.ErrOrStderr(),
	})
}

func localHostBaseContext(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}
	return context.Background()
}
