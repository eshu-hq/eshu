// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	"github.com/eshu-hq/eshu/go/internal/localmcp"
)

type localIndexOptions struct {
	Worktree string
	Full     bool
	JSON     bool
	Quiet    bool
}

type localMCPOptions struct {
	Worktree  string
	Surface   localmcp.Surface
	Shape     resultshape.Mode
	Compact   bool
	AutoIndex bool
}

// Package-level injectable runners bound by Wave 2 to *localgraph.Store,
// *localgraphquery.Service, and *localmcp.Server.
var (
	runLocalIndex = defaultRunLocalIndex
	runLocalMCP   = defaultRunLocalMCP
)

func init() {
	localCmd := &cobra.Command{
		Use:   "local",
		Short: "Zero-Docker embedded SQLite code-graph mode",
		Long: strings.TrimSpace(`
Zero-Docker embedded SQLite code-graph indexing, stdio MCP serving, and git
hook automation for single-machine and coding-agent workflows.
`),
	}
	rootCmd.AddCommand(localCmd)

	indexCmd := &cobra.Command{
		Use:   "index",
		Short: "Index a local worktree into the embedded SQLite code graph",
		RunE:  execLocalIndex,
	}
	indexCmd.Flags().String("worktree", "", "Git worktree or directory root to index (defaults to current working directory)")
	indexCmd.Flags().Bool("full", false, "Force a full rebuild instead of incremental sync")
	indexCmd.Flags().Bool("json", false, "Emit indexing statistics as JSON")
	indexCmd.Flags().Bool("quiet", false, "Suppress non-error output")
	localCmd.AddCommand(indexCmd)

	mcpCmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the zero-Docker stdio MCP server over the local SQLite code graph",
		RunE:  execLocalMCP,
	}
	mcpCmd.Flags().String("worktree", "", "Git worktree or directory root to serve (defaults to current working directory)")
	mcpCmd.Flags().String("surface", string(localmcp.SurfaceCoreRouter), "MCP tool surface: core_router, router, or full")
	mcpCmd.Flags().String("shape", string(resultshape.Structured), "MCP tool result shape: structured or dual")
	mcpCmd.Flags().Bool("compact", true, "Emit terse single-line text summaries and compact JSON")
	mcpCmd.Flags().Bool("auto-index", true, "Refresh the local SQLite index automatically before answering tool calls")
	localCmd.AddCommand(mcpCmd)

	hooksCmd := &cobra.Command{
		Use:   "hooks",
		Short: "Manage git auto-refresh hooks and MCP client configuration snippets",
	}
	localCmd.AddCommand(hooksCmd)

	hooksInstallCmd := &cobra.Command{
		Use:   "install",
		Short: "Install or uninstall post-commit and post-checkout incremental index hooks",
		RunE:  execLocalHooksInstall,
	}
	hooksInstallCmd.Flags().String("worktree", "", "Git worktree root whose hooks directory will be updated")
	hooksInstallCmd.Flags().Bool("uninstall", false, "Remove Eshu local code-graph blocks from git hooks")
	hooksInstallCmd.Flags().Bool("dry-run", false, "Report planned hook changes without modifying files")
	hooksInstallCmd.Flags().Bool("sync", false, "Run hook indexing synchronously instead of in the background")
	hooksInstallCmd.Flags().String("binary", "", "Explicit eshu binary path written into hook blocks")
	hooksInstallCmd.Flags().Bool("allow-external-hooks-dir", false, "Allow modifying git hooks when core.hooksPath resolves outside the repository git common directory")
	hooksCmd.AddCommand(hooksInstallCmd)

	hooksSnippetCmd := &cobra.Command{
		Use:   "snippet",
		Short: "Print a zero-Docker stdio MCP client configuration snippet",
		RunE:  execLocalHooksSnippet,
	}
	hooksSnippetCmd.Flags().String("client", localmcp.ClientClaude, "Target client format: claude, codex, or antigravity")
	hooksSnippetCmd.Flags().String("worktree", "", "Git worktree root passed to --worktree in the generated snippet")
	hooksCmd.AddCommand(hooksSnippetCmd)
}

func execLocalIndex(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu local index accepts flags only, got %d argument(s)", len(args))
	}
	worktree, err := cmd.Flags().GetString("worktree")
	if err != nil {
		return err
	}
	full, err := cmd.Flags().GetBool("full")
	if err != nil {
		return err
	}
	asJSON, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	quiet, err := cmd.Flags().GetBool("quiet")
	if err != nil {
		return err
	}
	return runLocalIndex(cmd, localIndexOptions{
		Worktree: strings.TrimSpace(worktree),
		Full:     full,
		JSON:     asJSON,
		Quiet:    quiet,
	})
}

func execLocalMCP(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu local mcp accepts flags only, got %d argument(s)", len(args))
	}
	worktree, err := cmd.Flags().GetString("worktree")
	if err != nil {
		return err
	}
	rawSurface, err := cmd.Flags().GetString("surface")
	if err != nil {
		return err
	}
	surface, err := localmcp.ParseSurface(rawSurface)
	if err != nil {
		return err
	}
	rawShape, err := cmd.Flags().GetString("shape")
	if err != nil {
		return err
	}
	shape, err := parseLocalResultShape(rawShape)
	if err != nil {
		return err
	}
	compact, err := cmd.Flags().GetBool("compact")
	if err != nil {
		return err
	}
	autoIndex, err := cmd.Flags().GetBool("auto-index")
	if err != nil {
		return err
	}
	return runLocalMCP(cmd, localMCPOptions{
		Worktree:  strings.TrimSpace(worktree),
		Surface:   surface,
		Shape:     shape,
		Compact:   compact,
		AutoIndex: autoIndex,
	})
}

func parseLocalResultShape(raw string) (resultshape.Mode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return resultshape.Structured, nil
	}
	return resultshape.Parse(trimmed)
}

func execLocalHooksInstall(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu local hooks install accepts flags only, got %d argument(s)", len(args))
	}
	worktree, err := cmd.Flags().GetString("worktree")
	if err != nil {
		return err
	}
	uninstall, err := cmd.Flags().GetBool("uninstall")
	if err != nil {
		return err
	}
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return err
	}
	syncMode, err := cmd.Flags().GetBool("sync")
	if err != nil {
		return err
	}
	binary, err := cmd.Flags().GetString("binary")
	if err != nil {
		return err
	}
	allowExternal, err := cmd.Flags().GetBool("allow-external-hooks-dir")
	if err != nil {
		return err
	}

	hookOpts := localmcp.HookOptions{
		DryRun:                dryRun,
		Sync:                  syncMode,
		Binary:                binary,
		AllowExternalHooksDir: allowExternal,
	}
	var result localmcp.HookInstallResult
	if uninstall {
		result, err = localmcp.UninstallHooksWithOptions(worktree, hookOpts)
	} else {
		result, err = localmcp.InstallHooks(worktree, hookOpts)
	}
	if err != nil {
		return err
	}

	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(result)
}

func execLocalHooksSnippet(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu local hooks snippet accepts flags only, got %d argument(s)", len(args))
	}
	client, err := cmd.Flags().GetString("client")
	if err != nil {
		return err
	}
	worktree, err := cmd.Flags().GetString("worktree")
	if err != nil {
		return err
	}
	snippet, err := localmcp.ClientSnippet(client, worktree)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(cmd.OutOrStdout(), snippet)
	return err
}
