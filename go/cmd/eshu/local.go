// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	localhooks "github.com/eshu-hq/eshu/go/internal/eshulocal/hooks"
)

// Surface selects which tools eshu-mcp advertises in local SQLite stdio mode.
type Surface string

const (
	// SurfaceCoreRouter advertises the high-signal coding-agent tools plus the
	// find_tool/call_tool router (default).
	SurfaceCoreRouter Surface = "core_router"
	// SurfaceRouter advertises only find_tool and call_tool.
	SurfaceRouter Surface = "router"
	// SurfaceFull advertises all local domain tools plus find_tool and call_tool.
	SurfaceFull Surface = "full"
)

// ParseSurface validates and normalizes a local MCP surface name. An empty
// value defaults to SurfaceCoreRouter.
func ParseSurface(raw string) (Surface, error) {
	switch Surface(strings.ToLower(strings.TrimSpace(raw))) {
	case "", SurfaceCoreRouter:
		return SurfaceCoreRouter, nil
	case SurfaceRouter:
		return SurfaceRouter, nil
	case SurfaceFull:
		return SurfaceFull, nil
	default:
		return "", fmt.Errorf("unknown local MCP surface %q (want core_router, router, or full)", raw)
	}
}

type localIndexOptions struct {
	Worktree    string
	Full        bool
	JSON        bool
	Quiet       bool
	SCIP        string
	GoTypeCheck bool
}

type localDeadCodeOptions struct {
	Worktree         string
	Scope            string
	JSON             bool
	Limit            int
	Offset           int
	ClosedWorld      bool
	IncludeGenerated bool
	GoTypeCheck      bool
}

type localMCPOptions struct {
	Worktree  string
	Surface   Surface
	Shape     resultshape.Mode
	Compact   bool
	AutoIndex bool
}

// Package-level injectable runners bound to *localgraph.Store for indexing and
// the eshu-mcp stdio delegation bridge for MCP serving.
var (
	runLocalIndex    = defaultRunLocalIndex
	runLocalMCP      = defaultRunLocalMCP
	runLocalDeadCode = defaultRunLocalDeadCode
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
	indexCmd.Flags().String("scip", "", "Optional SCIP index file (index.scip) to ingest exact call/reference edges after indexing")
	indexCmd.Flags().Bool("go-typecheck", false, "Run compiler-exact Go analysis (compiler_go edges, blockers, roots) after indexing")
	localCmd.AddCommand(indexCmd)

	deadCodeCmd := &cobra.Command{
		Use:   "dead-code",
		Short: "Evaluate per-scope exact dead code over the local SQLite code graph",
		RunE:  execLocalDeadCode,
	}
	deadCodeCmd.Flags().String("worktree", "", "Git worktree or directory root to evaluate (defaults to current working directory)")
	deadCodeCmd.Flags().String("scope", "", "Scope path prefix to certify and report (defaults to whole worktree)")
	deadCodeCmd.Flags().Bool("json", false, "Emit the full dead-code report as JSON")
	deadCodeCmd.Flags().Int("limit", 0, "Maximum dead and test-only candidates to return per list (0 means evaluator default)")
	deadCodeCmd.Flags().Int("offset", 0, "Candidate page offset (any offset withholds exact truth)")
	deadCodeCmd.Flags().Bool("closed-world", false, "Treat exported library symbols as dead-code candidates instead of public-API roots")
	deadCodeCmd.Flags().Bool("include-generated", false, "Include generated Go files as dead-code candidates")
	deadCodeCmd.Flags().Bool("go-typecheck", false, "Index and run compiler-exact Go analysis before evaluating")
	localCmd.AddCommand(deadCodeCmd)

	mcpCmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the zero-Docker stdio MCP server over the local SQLite code graph",
		RunE:  execLocalMCP,
	}
	mcpCmd.Flags().String("worktree", "", "Git worktree or directory root to serve (defaults to current working directory)")
	mcpCmd.Flags().String("surface", string(SurfaceCoreRouter), "MCP tool surface: core_router, router, or full")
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
	hooksSnippetCmd.Flags().String("client", localhooks.ClientClaude, "Target client format: claude, codex, or antigravity")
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
	scipPath, err := cmd.Flags().GetString("scip")
	if err != nil {
		return err
	}
	goTypeCheck, err := cmd.Flags().GetBool("go-typecheck")
	if err != nil {
		return err
	}
	return runLocalIndex(cmd, localIndexOptions{
		Worktree:    strings.TrimSpace(worktree),
		Full:        full,
		JSON:        asJSON,
		Quiet:       quiet,
		SCIP:        strings.TrimSpace(scipPath),
		GoTypeCheck: goTypeCheck,
	})
}

func execLocalDeadCode(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("eshu local dead-code accepts flags only, got %d argument(s)", len(args))
	}
	flags := cmd.Flags()
	worktree, err := flags.GetString("worktree")
	if err != nil {
		return err
	}
	scope, err := flags.GetString("scope")
	if err != nil {
		return err
	}
	asJSON, err := flags.GetBool("json")
	if err != nil {
		return err
	}
	limit, err := flags.GetInt("limit")
	if err != nil {
		return err
	}
	offset, err := flags.GetInt("offset")
	if err != nil {
		return err
	}
	closedWorld, err := flags.GetBool("closed-world")
	if err != nil {
		return err
	}
	includeGenerated, err := flags.GetBool("include-generated")
	if err != nil {
		return err
	}
	goTypeCheck, err := flags.GetBool("go-typecheck")
	if err != nil {
		return err
	}
	return runLocalDeadCode(cmd, localDeadCodeOptions{
		Worktree:         strings.TrimSpace(worktree),
		Scope:            strings.TrimSpace(scope),
		JSON:             asJSON,
		Limit:            limit,
		Offset:           offset,
		ClosedWorld:      closedWorld,
		IncludeGenerated: includeGenerated,
		GoTypeCheck:      goTypeCheck,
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
	surface, err := ParseSurface(rawSurface)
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

	hookOpts := localhooks.HookOptions{
		DryRun:                dryRun,
		Sync:                  syncMode,
		Binary:                binary,
		AllowExternalHooksDir: allowExternal,
	}
	var result localhooks.HookInstallResult
	if uninstall {
		result, err = localhooks.UninstallHooksWithOptions(worktree, hookOpts)
	} else {
		result, err = localhooks.InstallHooks(worktree, hookOpts)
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
	snippet, err := localhooks.ClientSnippet(client, worktree)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(cmd.OutOrStdout(), snippet)
	return err
}
