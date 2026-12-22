// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
)

var adminNVDBaselineCmd = &cobra.Command{
	Use:   "nvd-baseline",
	Short: "NVD historical baseline loader pause, resume, and status controls",
}

func init() {
	adminCmd.AddCommand(adminNVDBaselineCmd)
	adminNVDBaselineCmd.AddCommand(newAdminNVDBaselinePauseCmd())
	adminNVDBaselineCmd.AddCommand(newAdminNVDBaselineResumeCmd())
	adminNVDBaselineCmd.AddCommand(newAdminNVDBaselineStatusCmd())
}

// newAdminNVDBaselinePauseCmd builds `eshu admin nvd-baseline pause` (#10829).
func newAdminNVDBaselinePauseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pause",
		Short: "Pause an NVD baseline loader run at its current checkpoint",
		Long: "Sets the single-writer operator pause flag for one NVD baseline run " +
			"so the coordinator holds strictly at its current checkpoint position " +
			"(hold reason: baseline_paused) without losing or advancing state. " +
			"Requires an admin token.",
		RunE: runAdminNVDBaselinePause,
	}
	cmd.Flags().String("run-id", "", "Required: NVD baseline run id (baseline_run_id)")
	cmd.Flags().String("reason", "", "Required: why the baseline loader is being paused")
	cmd.Flags().String("actor", "", "Required: operator identifier recorded in the controls row and audit log")
	addRemoteFlags(cmd)
	return cmd
}

// newAdminNVDBaselineResumeCmd builds `eshu admin nvd-baseline resume` (#10829).
func newAdminNVDBaselineResumeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resume",
		Short: "Resume a paused NVD baseline loader run from its checkpoint",
		Long: "Clears the operator pause flag for one NVD baseline run so the " +
			"coordinator resumes planning from its exact stored checkpoint position. " +
			"Requires an admin token.",
		RunE: runAdminNVDBaselineResume,
	}
	cmd.Flags().String("run-id", "", "Required: NVD baseline run id (baseline_run_id)")
	cmd.Flags().String("reason", "", "Required: why resuming the baseline loader is safe")
	cmd.Flags().String("actor", "", "Required: operator identifier recorded in the controls row and audit log")
	addRemoteFlags(cmd)
	return cmd
}

// newAdminNVDBaselineStatusCmd builds `eshu admin nvd-baseline status` (#10829).
func newAdminNVDBaselineStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect the operator pause control status of an NVD baseline run",
		Long: "Reads the single-writer controls row for one NVD baseline run and " +
			"reports whether it is paused (baseline_paused) or running. " +
			"Requires an admin token.",
		RunE: runAdminNVDBaselineStatus,
	}
	cmd.Flags().String("run-id", "", "Required: NVD baseline run id (baseline_run_id)")
	addRemoteFlags(cmd)
	return cmd
}

func runAdminNVDBaselinePause(cmd *cobra.Command, _ []string) error {
	runID, _ := cmd.Flags().GetString("run-id")
	reason, _ := cmd.Flags().GetString("reason")
	actor, _ := cmd.Flags().GetString("actor")
	result, err := admin.PauseNVDBaseline(apiClientFromCmd(cmd), admin.NVDBaselineControlInput{
		BaselineRunID: runID,
		Reason:        reason,
		Actor:         actor,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminNVDBaselineResume(cmd *cobra.Command, _ []string) error {
	runID, _ := cmd.Flags().GetString("run-id")
	reason, _ := cmd.Flags().GetString("reason")
	actor, _ := cmd.Flags().GetString("actor")
	result, err := admin.ResumeNVDBaseline(apiClientFromCmd(cmd), admin.NVDBaselineControlInput{
		BaselineRunID: runID,
		Reason:        reason,
		Actor:         actor,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminNVDBaselineStatus(cmd *cobra.Command, _ []string) error {
	runID, _ := cmd.Flags().GetString("run-id")
	result, err := admin.NVDBaselineStatus(apiClientFromCmd(cmd), runID)
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}
