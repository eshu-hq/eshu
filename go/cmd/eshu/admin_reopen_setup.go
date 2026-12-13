// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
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
// policy enforcement lives in admin.ReopenSetup so refused attempts against a
// configured Postgres DSN also record a durable setup_reopen_denied audit row.
func newAdminReopenSetupCmd() *cobra.Command {
	reopenCmd := &cobra.Command{
		Use:   "reopen-setup",
		Short: "Explicitly reopen the first-run setup wizard (requires ESHU_AUTH_SETUP_REOPEN=true and --confirm)",
		Long: "Clears setup_completed_at on the deployment's bootstrap credential row " +
			"so the first-run setup wizard becomes reachable again, and records a " +
			"durable setup_reopened governance audit event. Fails closed unless " +
			"ESHU_AUTH_SETUP_REOPEN=true is set in the environment AND --confirm is passed. " +
			"When ESHU_SETUP_TOKEN[_FILE] is not configured, run " +
			"`eshu admin reset-initial-credential --username <current-username>` next " +
			"to issue a fresh bootstrap credential for the reopened wizard.",
		RunE: runAdminReopenSetup,
	}
	reopenCmd.Flags().Bool("confirm", false, "Required explicit confirmation to reopen first-run setup")
	return reopenCmd
}

func runAdminReopenSetup(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	allowReopen := strings.EqualFold(strings.TrimSpace(os.Getenv(adminSetupReopenEnv)), "true")
	confirm, _ := cmd.Flags().GetBool("confirm")

	// When ESHU_POSTGRES_DSN is configured, always open DB and delegate to
	// admin.ReopenSetup so refused attempts also write a durable
	// setup_reopen_denied governance audit event. When DSN is unset and the
	// policy check already refuses, fail closed with the policy error directly.
	if strings.TrimSpace(os.Getenv(adminCredentialDSNEnv)) == "" && (!allowReopen || !confirm) {
		return admin.ReopenSetup(ctx, nil, allowReopen, confirm)
	}

	db, err := openAdminCredentialDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := admin.ReopenSetup(ctx, pgstorage.SQLDB{DB: db}, allowReopen, confirm); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(),
		"first-run setup reopened (audited as setup_reopened)\n"+
			"Next step: if ESHU_SETUP_TOKEN[_FILE] is not configured, run "+
			"`eshu admin reset-initial-credential --username <current-username>` "+
			"to issue a fresh bootstrap credential for the reopened wizard.")
	return nil
}
