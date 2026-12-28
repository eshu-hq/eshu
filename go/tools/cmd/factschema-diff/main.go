// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// options holds the parsed CLI flags for one factschema-diff invocation.
type options struct {
	repoRoot      string
	schemaDir     string
	baseSchemaDir string
	baseRef       string
	explicitOK    bool // true when -base-ref was set explicitly by the caller
}

const helpText = `factschema-diff diffs generated JSON Schemas from
github.com/eshu-hq/eshu-sdk/factschema/schema against a baseline and fails when
a schema changed in a way that breaks compatibility without a corresponding
major version bump (Contract System v1 section 5). A breaking change is:
removing or renaming a field (a required field always; an optional field when
the baseline is fail-closed with additionalProperties:false), narrowing a type
(including a nested map-value or array-item type), widening the required set,
adding a new required field, or deleting an entire schema file.

Baseline resolution:
  Default mode (when -schema-dir and -base-schema-dir are omitted) reads the
  pinned github.com/eshu-hq/eshu-sdk/factschema version from go/go.mod at
  -base-ref (default: the merge-base of HEAD against origin/main) and HEAD,
  fails closed on any replace directive for that module, exits 0 with 0 diffs
  when both pin the same version, and otherwise downloads both versions via
  "go mod download -json" and diffs their schema/ directories.

  Directory mode (-base-schema-dir and -schema-dir both set) compares two
  schema directories directly on disk.

  Git-path mode (-schema-dir set without -base-schema-dir) compares every
  schema file under -schema-dir against its counterpart at -base-ref. A schema
  file with NO counterpart at the baseline ref (a brand new fact kind) is NOT a
  break — it passes unconditionally, since there is nothing to have broken.

Exit status:
  0  no breaking changes detected.
  1  one or more breaking changes detected, or a usage/git/module error occurred.
     Every breaking-change failure names the specific field and violation
     type (removed_required_field, removed_field, narrowed_type,
     widened_required, added_required_field, removed_schema) so an
     external collector author can act on it without asking a human.

Flags:
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	return runWithDownloader(args, stdout, stderr, nil)
}

func runWithDownloader(args []string, stdout, stderr io.Writer, download moduleDownloadFunc) error {
	opts, err := parseOptions(args, stderr)
	if err != nil {
		return err
	}

	if opts.baseSchemaDir != "" {
		if opts.schemaDir == "" {
			return errors.New("factschema-diff: -base-schema-dir requires -schema-dir")
		}
		return compareSchemaDirs(opts.baseSchemaDir, opts.schemaDir, opts.baseSchemaDir, stdout, stderr)
	}

	baseRef := opts.baseRef
	if !opts.explicitOK {
		resolved, err := mergeBaseRef(opts.repoRoot, "origin/main")
		if err != nil {
			return fmt.Errorf("factschema-diff: resolve default -base-ref (merge-base against origin/main): %w", err)
		}
		baseRef = resolved
	}

	if opts.schemaDir == "" {
		return runPinUpgradeDiff(opts, baseRef, stdout, stderr, download)
	}

	relSchemaDir, err := filepath.Rel(opts.repoRoot, opts.schemaDir)
	if err != nil {
		return fmt.Errorf("factschema-diff: compute schema dir relative to repo root: %w", err)
	}
	relSchemaDir = filepath.ToSlash(relSchemaDir)

	currentFiles, err := listSchemaFiles(opts.schemaDir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("factschema-diff: list current schema files in %s: %w", opts.schemaDir, err)
	}
	baselineFiles, err := listBaselineSchemaFiles(opts.repoRoot, baseRef, relSchemaDir)
	if err != nil {
		return fmt.Errorf("factschema-diff: list baseline schema files at %s: %w", baseRef, err)
	}

	return diffSchemas(
		stdout,
		stderr,
		baseRef,
		opts.schemaDir,
		currentFiles,
		baselineFiles,
		func(name string) ([]byte, error) {
			// #nosec G304,G703 -- name comes from listSchemaFiles(opts.schemaDir) within the explicit schema directory.
			return os.ReadFile(filepath.Join(opts.schemaDir, name))
		},
		func(name string) ([]byte, bool, error) {
			return showAtRef(opts.repoRoot, baseRef, relSchemaDir+"/"+name)
		},
	)
}

func compareSchemaDirs(baseDir, currentDir, baselineLabel string, stdout, stderr io.Writer) error {
	baseFiles, err := listSchemaFiles(baseDir)
	if err != nil {
		return fmt.Errorf("factschema-diff: list baseline schema files in %s: %w", baseDir, err)
	}
	currentFiles, err := listSchemaFiles(currentDir)
	if err != nil {
		return fmt.Errorf("factschema-diff: list current schema files in %s: %w", currentDir, err)
	}
	baseSet := toStringSet(baseFiles)
	return diffSchemas(
		stdout,
		stderr,
		baselineLabel,
		currentDir,
		currentFiles,
		baseFiles,
		func(name string) ([]byte, error) {
			// #nosec G304,G703 -- name comes from listSchemaFiles(currentDir) within the explicit schema directory.
			return os.ReadFile(filepath.Join(currentDir, name))
		},
		func(name string) ([]byte, bool, error) {
			if !baseSet[name] {
				return nil, false, nil
			}
			// #nosec G304,G703 -- name comes from listSchemaFiles(baseDir) within the explicit schema directory.
			data, err := os.ReadFile(filepath.Join(baseDir, name))
			if err != nil {
				return nil, false, err
			}
			return data, true, nil
		},
	)
}

func diffSchemas(
	stdout, stderr io.Writer,
	baselineLabel, currentLabel string,
	currentFiles, baselineFiles []string,
	readCurrent func(name string) ([]byte, error),
	readBaseline func(name string) ([]byte, bool, error),
) error {
	currentSet := toStringSet(currentFiles)

	// Compare the UNION of baseline and current schema files. A deletion (a
	// baseline path with no current counterpart) is caught here; a
	// current-only path (a new schema) is a pass. Enumerating only the
	// current tree would let a whole-contract deletion slip through silently.
	names := unionSorted(currentFiles, baselineFiles)
	if len(names) == 0 {
		_, _ = fmt.Fprintf(stdout, "factschema-diff: no schema files at %s or under %s, nothing to check\n", baselineLabel, currentLabel)
		return nil
	}

	var failed bool
	for _, name := range names {
		baseline, hasBaseline, err := readBaseline(name)
		if err != nil {
			return fmt.Errorf("factschema-diff: read baseline schema %s at %s: %w", name, baselineLabel, err)
		}

		if !currentSet[name] {
			if hasBaseline {
				failed = true
				removed := Violation{
					Kind:    ViolationRemovedSchema,
					Field:   name,
					Message: "schema file was present at the baseline and has been removed; deleting a fact-kind payload contract is a breaking change",
				}
				_, _ = fmt.Fprintf(stderr, "factschema-diff: %s: %s\n", name, removed.String())
			}
			continue
		}

		current, err := readCurrent(name)
		if err != nil {
			return fmt.Errorf("factschema-diff: read current schema %s: %w", name, err)
		}

		if !hasBaseline {
			_, _ = fmt.Fprintf(stdout, "factschema-diff: %s has no baseline counterpart at %s (new schema) — pass\n", name, baselineLabel)
			continue
		}

		violations, err := compareSchemas(name, baseline, current)
		if err != nil {
			return fmt.Errorf("factschema-diff: compare %s against baseline: %w", name, err)
		}
		if len(violations) == 0 {
			_, _ = fmt.Fprintf(stdout, "factschema-diff: %s — no breaking changes\n", name)
			continue
		}

		failed = true
		for _, v := range violations {
			_, _ = fmt.Fprintf(stderr, "factschema-diff: %s: %s\n", name, v.String())
		}
	}

	if failed {
		return fmt.Errorf("factschema-diff: one or more schemas broke compatibility without a major version bump (see violations above)")
	}
	return nil
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	flags := flag.NewFlagSet("factschema-diff", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, helpText)
		flags.PrintDefaults()
	}

	opts := options{}
	flags.StringVar(&opts.repoRoot, "repo-root", ".", "repository root (used to read go/go.mod and to run git)")
	flags.StringVar(&opts.schemaDir, "schema-dir", "", "optional directory containing current JSON Schemas (when omitted, compares pinned github.com/eshu-hq/eshu-sdk/factschema versions)")
	flags.StringVar(&opts.baseSchemaDir, "base-schema-dir", "", "optional baseline directory containing JSON Schemas (requires -schema-dir; compares two directories on disk)")
	flags.StringVar(&opts.baseRef, "base-ref", "", "git ref to diff against (default: merge-base of HEAD against origin/main)")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}

	opts.repoRoot = strings.TrimSpace(opts.repoRoot)
	if opts.repoRoot == "" {
		opts.repoRoot = "."
	}
	opts.schemaDir = strings.TrimSpace(opts.schemaDir)
	opts.baseSchemaDir = strings.TrimSpace(opts.baseSchemaDir)
	if strings.TrimSpace(opts.baseRef) != "" {
		opts.explicitOK = true
	}
	return opts, nil
}

// listSchemaFiles returns the sorted base names of every *.schema.json file
// directly under dir.
func listSchemaFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".schema.json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// listBaselineSchemaFiles returns the sorted base names of every
// *.schema.json file tracked under relSchemaDir at baseRef, via
// `git ls-tree -r --name-only <ref> -- <relSchemaDir>`. It reuses gitOutput,
// which carries the #nosec G204 annotation for the internal git invocation.
// An empty relSchemaDir at the ref (the directory did not exist yet) returns
// no names and no error.
func listBaselineSchemaFiles(repoRoot, baseRef, relSchemaDir string) ([]string, error) {
	out, err := gitOutput(repoRoot, "ls-tree", "-r", "--name-only", baseRef, "--", relSchemaDir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasSuffix(line, ".schema.json") {
			continue
		}
		// git returns repo-relative paths; reduce to the base name so both
		// sides key on the same identifier.
		names = append(names, path.Base(line))
	}
	sort.Strings(names)
	return names, nil
}

// toStringSet builds a set from a slice of names.
func toStringSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// unionSorted returns the sorted, de-duplicated union of two name slices.
func unionSorted(a, b []string) []string {
	set := make(map[string]struct{}, len(a)+len(b))
	for _, n := range a {
		set[n] = struct{}{}
	}
	for _, n := range b {
		set[n] = struct{}{}
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// mergeBaseRef resolves `git merge-base HEAD <ref>` from repoRoot, returning
// the merge-base commit SHA to diff against.
func mergeBaseRef(repoRoot, ref string) (string, error) {
	out, err := gitOutput(repoRoot, "merge-base", "HEAD", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// showAtRef reads path as it existed at ref via `git show <ref>:<path>`. It
// returns ok=false (with no error) when the path did not exist at ref — the
// "new schema, no baseline counterpart" case this gate treats as a pass.
func showAtRef(repoRoot, ref, path string) ([]byte, bool, error) {
	// #nosec G204 -- ref is a git SHA (merge-base) or an operator-set -base-ref flag, and path is a schema filename from listSchemaFiles(schemaDir); both are internal CI-gate inputs, not untrusted external data.
	cmd := exec.Command("git", "show", ref+":"+path)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr := string(exitErr.Stderr)
			if strings.Contains(stderr, "does not exist") || strings.Contains(stderr, "exists on disk, but not in") {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("git show %s:%s: %w: %s", ref, path, err, stderr)
		}
		return nil, false, fmt.Errorf("git show %s:%s: %w", ref, path, err)
	}
	return out, true, nil
}

func gitOutput(repoRoot string, args ...string) (string, error) {
	// #nosec G204 -- args are internal git subcommands (e.g. "merge-base HEAD <ref>") constructed by this tool, not untrusted input.
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, string(exitErr.Stderr))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
