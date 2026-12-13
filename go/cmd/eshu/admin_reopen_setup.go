// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

const adminSetupReopenEnv = "ESHU_AUTH_SETUP_REOPEN"

func init() {
	adminCmd.AddCommand(newAdminReopenSetupCmd())
}

// newAdminReopenSetupCmd builds `eshu admin reopen-setup --confirm`
// (issue #12776). Both ESHU_AUTH_SETUP_REOPEN=true and --confirm are required;
// otherwise the command fails closed without modifying setup state.
func newAdminReopenSetupCmd() *cobra.Command {
	reopenCmd := &cobra.Command{
		Use:   "reopen-setup",
		Short: "Explicitly reopen the first-run setup wizard (requires ESHU_AUTH_SETUP_REOPEN=true and --confirm)",
		Long: "Clears setup_completed_at on the deployment's bootstrap credential row " +
			"so the first-run setup wizard becomes reachable again, and records a " +
			"durable setup_reopened governance audit event. Fails closed unless " +
			"ESHU_AUTH_SETUP_REOPEN=true is set in the environment AND --confirm is passed.",
		RunE: runAdminReopenSetup,
	}
	reopenCmd.Flags().Bool("confirm", false, "Required explicit confirmation to reopen first-run setup")
	return reopenCmd
}

func runAdminReopenSetup(cmd *cobra.Command, _ []string) error {
	allowReopen := strings.EqualFold(strings.TrimSpace(os.Getenv(adminSetupReopenEnv)), "true")
	confirm, _ := cmd.Flags().GetBool("confirm")
	if !allowReopen {
		return errors.New("reopening first-run setup is disabled; set ESHU_AUTH_SETUP_REOPEN=true and pass --confirm")
	}
	if !confirm {
		return errors.New("reopening first-run setup requires explicit confirmation; pass --confirm alongside ESHU_AUTH_SETUP_REOPEN=true")
	}

	ctx := cmd.Context()
	db, err := openAdminCredentialDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := admin.ReopenSetup(ctx, pgstorage.SQLDB{DB: db}, allowReopen, confirm); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "first-run setup reopened (audited as setup_reopened)")
	return nil
}
