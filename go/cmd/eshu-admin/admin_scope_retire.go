// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
	"github.com/spf13/cobra"
)

func newAdminScopeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scope",
		Short: "Standalone collector scope retirement administration",
	}
	cmd.AddCommand(newAdminScopeRetireCmd())
	cmd.AddCommand(newAdminScopeRetireStatusCmd())
	return cmd
}

func newAdminScopeRetireCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "retire",
		Short: "Retire orphaned non-repository standalone collector scopes (dry-run by default)",
		RunE:  runAdminScopeRetire,
	}
	cmd.Flags().StringArray("scope", nil, "Exact standalone ingestion scope ID to retire; repeatable, 1 to 25")
	cmd.Flags().String("reason", "", "Required when --dry-run=false: why this retirement is safe")
	cmd.Flags().String("idempotency-key", "", "Idempotency key; generated when empty and --dry-run=false")
	cmd.Flags().Bool("dry-run", true, "Validate preconditions and preview counts without mutating state")
	cmd.Flags().Bool("confirm", false, "Required when --dry-run=false to confirm the listed --scope IDs")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminScopeRetireStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "retire-status",
		Short: "Read status and progress of a standalone collector scope retirement",
		RunE:  runAdminScopeRetireStatus,
	}
	cmd.Flags().String("id", "", "Required: scope retirement ID (sr_...)")
	addRemoteFlags(cmd)
	return cmd
}

func runAdminScopeRetire(cmd *cobra.Command, _ []string) error {
	scopes, _ := cmd.Flags().GetStringArray("scope")
	reason, _ := cmd.Flags().GetString("reason")
	idempotencyKey, _ := cmd.Flags().GetString("idempotency-key")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	confirm, _ := cmd.Flags().GetBool("confirm")

	if !dryRun && strings.TrimSpace(idempotencyKey) == "" {
		generated, err := admin.NewRetireIdempotencyKey()
		if err != nil {
			return err
		}
		idempotencyKey = generated
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "generated idempotency key: %s (reuse it with --idempotency-key to retry)\n", idempotencyKey)
	}
	result, err := admin.RetireScopes(apiClientFromCmd(cmd), admin.ScopeRetireInput{
		ScopeIDs:       scopes,
		Reason:         reason,
		IdempotencyKey: idempotencyKey,
		DryRun:         dryRun,
		Confirm:        confirm,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminScopeRetireStatus(cmd *cobra.Command, _ []string) error {
	id, _ := cmd.Flags().GetString("id")
	result, err := admin.ScopeRetireStatus(apiClientFromCmd(cmd), id)
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}
