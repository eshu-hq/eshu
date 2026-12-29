// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Options configures a parser-relationship-kit verification run.
type Options struct {
	RepoRoot             string
	Base                 string
	GitHubEventName      string
	GitHubBaseRef        string
	RelocatedRustSrcRoot string // defaults to RepoRoot if it contains go/internal/parser/rust, else falls back to RepoRoot
}

// Run executes the `ci-gates parser-relationship-kit` CLI subcommand.
func Run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("parser-relationship-kit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repoRootFlag := fs.String("repo-root", "", "repository root directory (defaults to ESHU_PARSER_RELATIONSHIP_KIT_REPO_ROOT or git top-level)")
	baseFlag := fs.String("base", "", "diff base ref (defaults to ESHU_PARSER_RELATIONSHIP_KIT_BASE or git base resolution)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	repoRoot := *repoRootFlag
	if repoRoot == "" {
		repoRoot = os.Getenv("ESHU_PARSER_RELATIONSHIP_KIT_REPO_ROOT")
	}
	if repoRoot == "" {
		if out, err := gitOutput(".", "rev-parse", "--show-toplevel"); err == nil {
			repoRoot = strings.TrimSpace(string(out))
		}
	}
	if repoRoot == "" {
		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("resolve working directory: %w", err)
		}
		repoRoot = wd
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root %q: %w", repoRoot, err)
	}

	base := *baseFlag
	if base == "" {
		base = os.Getenv("ESHU_PARSER_RELATIONSHIP_KIT_BASE")
	}

	opts := Options{
		RepoRoot:        absRoot,
		Base:            base,
		GitHubEventName: os.Getenv("GITHUB_EVENT_NAME"),
		GitHubBaseRef:   os.Getenv("GITHUB_BASE_REF"),
	}
	return Check(opts, stdout, stderr)
}

// Check runs all parser-relationship-kit validations against opts.RepoRoot.
func Check(opts Options, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	rustSrcRoot := opts.RelocatedRustSrcRoot
	if rustSrcRoot == "" {
		rustSrcRoot = opts.RepoRoot
	}

	base := resolveDiffBase(opts.RepoRoot, opts.Base, opts.GitHubEventName, opts.GitHubBaseRef, stdout)

	ok := true
	changed, changedErr := resolveChangedFiles(opts.RepoRoot, base)
	if changedErr != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %v\n", changedErr)
		ok = false
	}

	if !validateRequiredDocs(opts.RepoRoot, stderr) {
		ok = false
	}
	if !validateDocumentedParserTestCommands(opts.RepoRoot, rustSrcRoot, stderr) {
		ok = false
	}
	if !validateParserBackingLedger(opts.RepoRoot, stderr) {
		ok = false
	}
	if !validateLanguageFeatureLedger(opts.RepoRoot, stderr) {
		ok = false
	}
	if !validateSupportMaturityMatrix(opts.RepoRoot, stderr) {
		ok = false
	}
	if !validateLanguagePages(opts.RepoRoot, stderr) {
		ok = false
	}
	if changedErr == nil && !validateDiffContracts(opts.RepoRoot, base, changed, stderr) {
		ok = false
	}

	if !ok {
		_, _ = fmt.Fprint(stderr, "\nParser and relationship extension changes must keep contribution docs,\n"+
			"language/query support claims, maturity matrices, tests, and\n"+
			"relationship proof paths in lockstep. Parse-only behavior is not\n"+
			"supported query behavior.\n")
		if changedErr != nil {
			return fmt.Errorf("parser, relationship, maturity, and docs gate failed: %w", changedErr)
		}
		return fmt.Errorf("parser, relationship, maturity, and docs gate failed")
	}

	_, _ = fmt.Fprintln(stdout, "verify-parser-relationship-kit: parser, relationship, maturity, and docs gate passed")
	return nil
}
