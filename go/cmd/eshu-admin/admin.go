// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
	secretcrypto "github.com/eshu-hq/eshu/go/internal/security/cipher"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/spf13/cobra"
)

// The administrative command tree. This file owns only process wiring: the
// cobra commands, their flags, reading those flags, building the *APIClient,
// and printing the decoded response. What each subcommand actually asks the
// API for -- endpoint, request body, and the replay safety checks -- lives in
// go/internal/cli/admin, which go/cmd/eshu-admin cannot host because this is
// `package main` and cannot grow subdirectories (issue #6059, epic #6053).
//
// Administrative commands register directly on the root (`eshu-admin facts`,
// `eshu-admin reindex`, and so on). The hidden `admin` command below carries
// a second, identical copy of the same tree so scripts and runbooks written
// against the old `eshu-admin admin ...` paths keep working. Each builder
// returns a fresh command tree because a cobra command can have only one
// parent.

var adminCmd = &cobra.Command{
	Use:    "admin",
	Short:  "Administrative operations",
	Hidden: true,
}

func init() {
	rootCmd.AddCommand(adminCmd)
	registerAdminCommands(rootCmd)
	registerAdminCommands(adminCmd)
	rootCmd.AddCommand(newStatusCmd())
}

// registerAdminCommands attaches one fresh copy of every administrative
// command to parent.
func registerAdminCommands(parent *cobra.Command) {
	parent.AddCommand(
		newAdminCollectorFailureCmd(),
		newAdminFactsCmd(),
		newAdminInitialCredentialCmd(),
		newAdminNVDBaselineCmd(),
		newAdminReindexCmd(),
		newAdminReopenSetupCmd(),
		newAdminRepositoryCmd(),
		newAdminResetInitialCredentialCmd(),
		newAdminScopeCmd(),
		newAdminTuningReportCmd(),
	)
}

func newAdminRepositoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repository",
		Short: "Repository retirement administration",
	}
	cmd.AddCommand(newAdminRepositoryRetireCmd())
	return cmd
}

func newAdminTuningReportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tuning-report",
		Short: "Show shared-projection tuning report",
		RunE:  runAdminTuningReport,
	}
	addRemoteFlags(cmd)
	return cmd
}

// newAdminReindexCmd builds `eshu-admin reindex`.
func newAdminReindexCmd() *cobra.Command {
	reindexCmd := &cobra.Command{
		Use:   "reindex",
		Short: "Force a full re-parse of every git repository, or of the repositories named with --repository",
		RunE:  runAdminReindex,
	}
	reindexCmd.Flags().String("ingester", "repository", "Ingester type (only repository is accepted)")
	reindexCmd.Flags().String("scope", "workspace", "Reindex scope: workspace, or repository (the default when --repository is set)")
	reindexCmd.Flags().StringArray("repository", nil, "Repository selector (repository ID, scope ID, name, slug, or path) to reindex; repeatable, 1 to 100")
	reindexCmd.Flags().Bool("force", true, "Force a full re-parse (false is rejected)")
	addRemoteFlags(reindexCmd)
	return reindexCmd
}

// newAdminRepositoryRetireCmd builds `eshu-admin repository retire`.
func newAdminRepositoryRetireCmd() *cobra.Command {
	retireCmd := &cobra.Command{
		Use:   "retire",
		Short: "Retire repositories: mark, fence, then purge their indexed state",
		RunE:  runAdminRepositoryRetire,
	}
	retireCmd.Flags().StringArray("repository", nil, "Repository selector (repository ID, scope ID, name, slug, or path) to retire; repeatable, 1 to 25")
	retireCmd.Flags().String("reason", "", "Required: why this retirement is safe")
	retireCmd.Flags().String("idempotency-key", "", "Idempotency key; one is generated when empty")
	addRemoteFlags(retireCmd)
	return retireCmd
}

func runAdminRepositoryRetire(cmd *cobra.Command, args []string) error {
	repositories, _ := cmd.Flags().GetStringArray("repository")
	reason, _ := cmd.Flags().GetString("reason")
	idempotencyKey, _ := cmd.Flags().GetString("idempotency-key")
	if strings.TrimSpace(idempotencyKey) == "" {
		// Mint and print the key before the POST: when the call fails
		// after the fence commits, the operator retries with this same
		// key instead of minting a fresh one into already_open. A
		// production retirement should still pass an explicit
		// --idempotency-key recorded with the change.
		generated, err := admin.NewRetireIdempotencyKey()
		if err != nil {
			return err
		}
		idempotencyKey = generated
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "generated idempotency key: %s (reuse it with --idempotency-key to retry)\n", idempotencyKey)
	}
	result, err := admin.Retire(apiClientFromCmd(cmd), admin.RetireInput{
		Repositories:   repositories,
		Reason:         reason,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminReindex(cmd *cobra.Command, args []string) error {
	ingester, _ := cmd.Flags().GetString("ingester")
	scope, _ := cmd.Flags().GetString("scope")
	force, _ := cmd.Flags().GetBool("force")
	repositories, _ := cmd.Flags().GetStringArray("repository")
	if len(repositories) > 0 && !cmd.Flags().Changed("scope") {
		scope = "repository"
	}
	result, err := admin.Reindex(apiClientFromCmd(cmd), admin.ReindexInput{
		Ingester:     ingester,
		Scope:        scope,
		Force:        force,
		Repositories: repositories,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminTuningReport(cmd *cobra.Command, args []string) error {
	result, err := admin.TuningReport(apiClientFromCmd(cmd))
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsList(cmd *cobra.Command, args []string) error {
	status, _ := cmd.Flags().GetString("status")
	scopeID, _ := cmd.Flags().GetString("scope-id")
	stage, _ := cmd.Flags().GetString("stage")
	failureClass, _ := cmd.Flags().GetString("failure-class")
	limit, _ := cmd.Flags().GetInt("limit")
	result, err := admin.ListWorkItems(apiClientFromCmd(cmd), admin.ListWorkItemsInput{
		Status:       status,
		ScopeID:      scopeID,
		Stage:        stage,
		FailureClass: failureClass,
		Limit:        limit,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsDecisions(cmd *cobra.Command, args []string) error {
	repoID, _ := cmd.Flags().GetString("repository-id")
	runID, _ := cmd.Flags().GetString("source-run-id")
	limit, _ := cmd.Flags().GetInt("limit")
	result, err := admin.ListDecisions(apiClientFromCmd(cmd), admin.ListDecisionsInput{
		RepositoryID: repoID,
		SourceRunID:  runID,
		Limit:        limit,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsReplay(cmd *cobra.Command, args []string) error {
	workItemID, _ := cmd.Flags().GetString("work-item-id")
	scopeID, _ := cmd.Flags().GetString("scope-id")
	stage, _ := cmd.Flags().GetString("stage")
	failureClass, _ := cmd.Flags().GetString("failure-class")
	reason, _ := cmd.Flags().GetString("reason")
	idempotencyKey, _ := cmd.Flags().GetString("idempotency-key")
	force, _ := cmd.Flags().GetBool("force")
	limit, _ := cmd.Flags().GetInt("limit")

	result, err := admin.Replay(apiClientFromCmd(cmd), admin.ReplayInput{
		WorkItemID:     workItemID,
		ScopeID:        scopeID,
		Stage:          stage,
		FailureClass:   failureClass,
		Reason:         reason,
		IdempotencyKey: idempotencyKey,
		Force:          force,
		Limit:          limit,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsDeadLetter(cmd *cobra.Command, args []string) error {
	workItemID, _ := cmd.Flags().GetString("work-item-id")
	scopeID, _ := cmd.Flags().GetString("scope-id")
	stage, _ := cmd.Flags().GetString("stage")
	failureClass, _ := cmd.Flags().GetString("failure-class")
	note, _ := cmd.Flags().GetString("note")
	limit, _ := cmd.Flags().GetInt("limit")
	result, err := admin.DeadLetter(apiClientFromCmd(cmd), admin.DeadLetterInput{
		WorkItemID:   workItemID,
		ScopeID:      scopeID,
		Stage:        stage,
		FailureClass: failureClass,
		Note:         note,
		Limit:        limit,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsSkip(cmd *cobra.Command, args []string) error {
	repoID, _ := cmd.Flags().GetString("repository-id")
	note, _ := cmd.Flags().GetString("note")
	result, err := admin.Skip(apiClientFromCmd(cmd), admin.SkipInput{
		RepositoryID: repoID,
		Note:         note,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsBackfill(cmd *cobra.Command, args []string) error {
	scopeID, _ := cmd.Flags().GetString("scope-id")
	generationID, _ := cmd.Flags().GetString("generation-id")
	note, _ := cmd.Flags().GetString("note")
	result, err := admin.Backfill(apiClientFromCmd(cmd), admin.BackfillInput{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Note:         note,
	})
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

func runAdminFactsReplayEvents(cmd *cobra.Command, args []string) error {
	limit, _ := cmd.Flags().GetInt("limit")
	result, err := admin.ListReplayEvents(apiClientFromCmd(cmd), limit)
	if err != nil {
		return err
	}
	printJSON(result)
	return nil
}

// eshu-admin initial-credential / reset-initial-credential (epic #4962,
// issue #4963).
//
// This file is the process wiring for both subcommands: it opens the direct
// Postgres connection (sql.Open("pgx", dsn) from ESHU_POSTGRES_DSN, the
// pattern the retired local host used), resolves the
// data-encryption keyring from the environment, reads the --username flag,
// and prints the result. The retrieval and reset logic itself lives in
// go/internal/cli/admin (issue #6059, epic #6053), which is where the
// rationale for going straight to Postgres rather than through the API is
// recorded.
//
// The retrieved or regenerated plaintext is printed to stdout exactly once
// per invocation and is never logged or written to any file by this command.
const (
	adminCredentialDSNEnv = "ESHU_POSTGRES_DSN" // #nosec G101 -- environment variable name, not a credential
)

func newAdminInitialCredentialCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "initial-credential",
		Short: "Retrieve the one-time generated bootstrap admin credential",
		RunE:  runAdminInitialCredential,
	}
}

func newAdminResetInitialCredentialCmd() *cobra.Command {
	resetInitialCredentialCmd := &cobra.Command{
		Use:   "reset-initial-credential",
		Short: "Regenerate and reseal the bootstrap admin credential",
		Long: "reset-initial-credential atomically rotates the bootstrap admin's " +
			"password and re-enrolls its MFA recovery-code factor, " +
			"so the printed recovery code below actually authenticates. It never " +
			"touches a TOTP factor the admin enrolled after bootstrap. Use this " +
			"when the original one-time credential was lost, expired under the " +
			"configured data-encryption key, or already consumed.",
		RunE: runAdminResetInitialCredential,
	}
	resetInitialCredentialCmd.Flags().String("username", "", "Username to seal into the new credential bundle; required only if the prior credential cannot be recovered to carry it forward")
	return resetInitialCredentialCmd
}

func runAdminInitialCredential(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	db, err := openAdminCredentialDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	keyring, err := secretcrypto.KeyringFromEnv(os.Getenv)
	if err != nil {
		return fmt.Errorf("resolve data-encryption key: %w", err)
	}

	payload, err := admin.RetrieveInitialCredential(ctx, pgstorage.SQLDB{DB: db}, keyring)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(),
		"username:      %s\npassword:      %s\nrecovery code: %s\n",
		payload.Username, payload.Password, payload.RecoveryCode)
	return nil
}

func runAdminResetInitialCredential(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	db, err := openAdminCredentialDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	keyring, err := secretcrypto.KeyringFromEnv(os.Getenv)
	if err != nil {
		return fmt.Errorf("resolve data-encryption key: %w", err)
	}

	username, _ := cmd.Flags().GetString("username")
	payload, err := admin.ResetInitialCredential(ctx, pgstorage.SQLDB{DB: db}, keyring, username)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(),
		"username:      %s\npassword:      %s\nrecovery code: %s\n",
		payload.Username, payload.Password, payload.RecoveryCode)
	return nil
}

// openAdminCredentialDB opens a direct Postgres connection from
// ESHU_POSTGRES_DSN, mirroring the retired local host's
// applyLocalBootstrap pattern.
func openAdminCredentialDB(ctx context.Context) (*sql.DB, error) {
	dsn := strings.TrimSpace(os.Getenv(adminCredentialDSNEnv))
	if dsn == "" {
		return nil, fmt.Errorf("%s is required", adminCredentialDSNEnv)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres connection: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres connection: %w", err)
	}
	return db, nil
}
