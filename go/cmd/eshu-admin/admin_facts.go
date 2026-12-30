// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "github.com/spf13/cobra"

// newAdminFactsCmd builds `eshu-admin facts` with a fresh copy of every fact
// work-item subcommand. The run functions live in admin.go beside the other
// administrative handlers.
func newAdminFactsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "facts",
		Short: "Fact work item administration",
	}
	cmd.AddCommand(
		newAdminFactsListCmd(),
		newAdminFactsDecisionsCmd(),
		newAdminFactsReplayCmd(),
		newAdminFactsDeadLetterCmd(),
		newAdminFactsSkipCmd(),
		newAdminFactsBackfillCmd(),
		newAdminFactsReplayEventsCmd(),
	)
	return cmd
}

func newAdminFactsListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List fact work items",
		RunE:  runAdminFactsList,
	}
	cmd.Flags().String("status", "", "Filter by status")
	cmd.Flags().String("scope-id", "", "Filter by ingestion scope ID")
	cmd.Flags().String("stage", "", "Filter by stage (projector|reducer)")
	cmd.Flags().String("failure-class", "", "Filter by failure class")
	cmd.Flags().Int("limit", 50, "Maximum results")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsDecisionsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "decisions",
		Short: "List projection decisions",
		RunE:  runAdminFactsDecisions,
	}
	cmd.Flags().String("repository-id", "", "Required: repository ID")
	cmd.Flags().String("source-run-id", "", "Required: source run ID")
	cmd.Flags().Int("limit", 50, "Maximum results")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsReplayCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replay",
		Short: "Replay failed work items back to pending",
		RunE:  runAdminFactsReplay,
	}
	cmd.Flags().String("work-item-id", "", "Specific work item ID")
	cmd.Flags().String("scope-id", "", "Filter by ingestion scope ID")
	cmd.Flags().String("stage", "", "Filter by stage (projector|reducer)")
	cmd.Flags().String("failure-class", "", "Filter by failure class")
	cmd.Flags().String("reason", "", "Required: why this replay is safe")
	cmd.Flags().String("idempotency-key", "", "Idempotency key; one is generated when empty")
	cmd.Flags().Bool("force", false, "Replay unsafe failure classes after addressing the cause")
	cmd.Flags().Int("limit", 25, "Maximum items to replay")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsDeadLetterCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dead-letter",
		Short: "Move work items to terminal failed state (needs --work-item-id, --scope-id, or --stage)",
		RunE:  runAdminFactsDeadLetter,
	}
	cmd.Flags().String("work-item-id", "", "Specific work item ID")
	cmd.Flags().String("scope-id", "", "Select by ingestion scope ID")
	cmd.Flags().String("stage", "", "Select by stage (projector|reducer)")
	cmd.Flags().String("failure-class", "", "Select by failure class")
	cmd.Flags().String("note", "", "Operator note")
	cmd.Flags().Int("limit", 0, "Maximum items to dead-letter; the API defaults to 100 when 0")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsSkipCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skip",
		Short: "Skip one repository's pending, retrying, or failed work items",
		RunE:  runAdminFactsSkip,
	}
	cmd.Flags().String("repository-id", "", "Required: repository ID, scope ID, or source key")
	cmd.Flags().String("note", "", "Operator note")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsBackfillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backfill",
		Short: "Create a fact backfill request (needs --scope-id or --generation-id)",
		RunE:  runAdminFactsBackfill,
	}
	cmd.Flags().String("scope-id", "", "Ingestion scope ID to backfill")
	cmd.Flags().String("generation-id", "", "Scope generation ID to backfill")
	cmd.Flags().String("note", "", "Operator note")
	addRemoteFlags(cmd)
	return cmd
}

func newAdminFactsReplayEventsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replay-events",
		Short: "List replay audit events",
		RunE:  runAdminFactsReplayEvents,
	}
	cmd.Flags().Int("limit", 50, "Maximum results")
	addRemoteFlags(cmd)
	return cmd
}
