// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command docs-cli-env-refs verifies public documentation references against
// the code-owned environment registry and the live Eshu Cobra command tree.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	envregistry "github.com/eshu-hq/eshu/go/internal/env/registry"
)

const (
	defaultCLITimeout             = 2 * time.Minute
	frozenCeilingReferenceCount   = 772
	frozenCeilingMembershipSHA256 = "9656cdce1e9588b02a520f847a1ee2eafc7220de7ebba0aa7a266da87d2d82ec"
	rootCommandBaselineToken      = "<root>"

	// pinnedSkippedEshuLines is the exact number of logical lines under
	// docs/public that invoke an `eshu` command and fall outside the supported
	// command-segment grammar. A line that merely carries the word `eshu` as an
	// argument, such as `docker compose logs eshu`, is not one of them: this
	// count is asserted in both directions, so over-reporting would fail the
	// gate on an unrelated docs edit. It is pinned in BOTH directions, the way the
	// retired dirgate grandfather rows were: growth means a new unparseable example
	// slipped in, and a shrink that is not re-pinned lets the population creep
	// back up under a stale number. Zero lines remain in docs/public after
	// profiling-and-concurrency.md (which held the lone backgrounded
	// `ESHU_PPROF_ADDR=… eshu graph start ... 2>&1 &` example) moved to
	// docs/internal/testing/ under #13321.
	pinnedSkippedEshuLines = 0

	// minAttributedEshuSegments is a floor, not a pin: it moves with ordinary
	// documentation edits, so pinning it would fail every docs PR. The floor
	// only has to catch the failure it exists for -- a scanner that stops
	// seeing shell fences and reports a clean run over a shrunken population.
	// docs/public attributes 195 segments today (VERIFIED by running the gate;
	// 190 before #6230 taught the scanner to see through `VAR=value` and `sudo`
	// prefixes, which added the five `ESHU_*=… eshu …` lines in docs/public,
	// four of them backslash-continued);
	// 156 is roughly four fifths of that, so deleting a whole page of examples
	// still passes while a collapse does not.
	minAttributedEshuSegments = 156
)

type options struct {
	docsRoot              string
	internalDocsRoot      string
	baseline              string
	ceiling               string
	eshu                  string
	update                bool
	pinnedSkipped         int
	minAttributed         int
	internalPinnedSkipped int
	internalMinAttributed int
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "docs-cli-env-refs: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	var opts options
	flags := flag.NewFlagSet("docs-cli-env-refs", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.StringVar(&opts.docsRoot, "docs-root", "../../docs/public", "public Markdown root")
	flags.StringVar(&opts.internalDocsRoot, "internal-docs-root", "", "optional internal Markdown root for CLI flag verification")
	flags.StringVar(&opts.baseline, "baseline", "../../scripts/baselines/docs-cli-env-refs-baseline.txt", "burn-down baseline")
	flags.StringVar(&opts.ceiling, "baseline-ceiling", "../../scripts/baselines/docs-cli-env-refs-ceiling.txt", "frozen initial-debt ceiling")
	flags.StringVar(&opts.eshu, "eshu", "", "built Eshu CLI binary")
	flags.BoolVar(&opts.update, "update", false, "regenerate the baseline")
	flags.IntVar(&opts.pinnedSkipped, "pinned-skipped-lines", pinnedSkippedEshuLines, "exact pinned count of Eshu command lines skipped as unsupported shell forms")
	flags.IntVar(&opts.minAttributed, "min-attributed-segments", minAttributedEshuSegments, "floor under the number of Eshu command segments the scanner attributes")
	flags.IntVar(&opts.internalPinnedSkipped, "internal-pinned-skipped-lines", internalPinnedSkippedEshuLines, "exact pinned count of internal-doc Eshu command lines skipped as unsupported shell forms")
	flags.IntVar(&opts.internalMinAttributed, "internal-min-attributed-segments", internalMinAttributedEshuSegments, "floor under the number of internal-doc Eshu command segments the scanner attributes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	if strings.TrimSpace(opts.eshu) == "" {
		return errors.New("-eshu is required")
	}

	refs, counts, err := scanDocs(opts.docsRoot)
	if err != nil {
		return err
	}
	// Always reported, including when either number is zero: a silent count
	// cannot be told apart from a scanner that stopped seeing shell fences.
	fmt.Fprintf(
		os.Stderr,
		"docs-cli-env-refs: %d Eshu command segment(s) attributed, %d Eshu command line(s) skipped as unsupported shell forms\n",
		counts.AttributedSegments, counts.SkippedLines,
	)
	if err := validateScanCoverage(counts, opts.pinnedSkipped, opts.minAttributed); err != nil {
		return err
	}
	cliCtx, cancel := context.WithTimeout(ctx, defaultCLITimeout)
	defer cancel()
	knownFlags, err := collectCLIFlags(cliCtx, opts.eshu)
	if err != nil {
		return err
	}
	unresolved := unresolvedReferences(refs, knownFlags)
	baseline, err := readBaseline(opts.baseline)
	if err != nil {
		return err
	}
	ceiling, err := readBaseline(opts.ceiling)
	if err != nil {
		return fmt.Errorf("read baseline ceiling: %w", err)
	}
	if err := validateFrozenCeiling(ceiling); err != nil {
		return err
	}
	if err := validateBaselineMembership(baseline, ceiling); err != nil {
		return err
	}
	if opts.update {
		if err := validateBaselineUpdate(unresolved, baseline); err != nil {
			return err
		}
		if err := writeBaseline(opts.baseline, unresolved); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "docs-cli-env-refs: baseline updated: %d unresolved reference(s)\n", len(unresolved))
		return nil
	}
	newRefs := difference(unresolved, baseline)
	if len(newRefs) > 0 {
		for _, ref := range newRefs {
			fmt.Fprintf(os.Stderr, "docs-cli-env-refs: %s cites unknown %s %s%s (not in %s)\n", ref.Document, ref.Kind, ref.Value, referenceScope(ref), opts.baseline)
		}
		return fmt.Errorf("%d documentation reference(s) are not registered or baselined", len(newRefs))
	}
	fmt.Fprintf(os.Stderr, "docs-cli-env-refs: OK: %d reference(s) checked, %d unresolved reference(s) baselined\n", len(refs), len(unresolved))
	if strings.TrimSpace(opts.internalDocsRoot) != "" {
		if err := checkInternalDocs(opts.internalDocsRoot, knownFlags, opts.internalPinnedSkipped, opts.internalMinAttributed); err != nil {
			return err
		}
	}
	return nil
}

// referenceScope names the command an unresolved flag was attributed to, so a
// failure on a piped or chained example says which segment owns the flag rather
// than leaving an operator to guess (#6108). Environment references have no
// command scope and render as an empty suffix.
func referenceScope(ref reference) string {
	if ref.Kind != referenceKindFlag {
		return ""
	}
	if ref.Command == "" {
		return " on command `eshu`"
	}
	return " on command `eshu " + strings.ReplaceAll(ref.Command, "/", " ") + "`"
}

// validateScanCoverage asserts the scanner inspected what it is supposed to
// inspect. Printing the counts is not enough: a number in a summary nobody
// checks is decoration, so the skipped population is an exact pin and the
// attributed population has a floor.
func validateScanCoverage(counts scanCounts, pinnedSkipped int, minAttributed int) error {
	switch {
	case counts.SkippedLines > pinnedSkipped:
		return fmt.Errorf(
			"skipped Eshu command lines (unsupported shell forms) grew from its pinned count of %d to %d: rewrite the example into the supported segment grammar (see go/tools/cmd/docs-cli-env-refs/README.md), or re-pin pinnedSkippedEshuLines with the reason",
			pinnedSkipped, counts.SkippedLines,
		)
	case counts.SkippedLines < pinnedSkipped:
		return fmt.Errorf(
			"skipped Eshu command lines (unsupported shell forms) shrank from its pinned count of %d to %d: re-pin pinnedSkippedEshuLines to %d in the same change, otherwise the population creeps back up against a stale number",
			pinnedSkipped, counts.SkippedLines, counts.SkippedLines,
		)
	case counts.AttributedSegments < minAttributed:
		return fmt.Errorf(
			"scanner attributed only %d Eshu command segment(s), below the code-owned floor of %d: coverage collapsed, so a clean result here proves nothing",
			counts.AttributedSegments, minAttributed,
		)
	}
	return nil
}

func validateFrozenCeiling(ceiling map[string]struct{}) error {
	if len(ceiling) != frozenCeilingReferenceCount {
		return fmt.Errorf(
			"frozen initial-debt ceiling differs from its code-owned reference count: got %d references, want %d",
			len(ceiling), frozenCeilingReferenceCount,
		)
	}
	digest := ceilingMembershipDigest(ceiling)
	if digest != frozenCeilingMembershipSHA256 {
		return fmt.Errorf("frozen initial-debt ceiling membership differs from its code-owned digest")
	}
	return nil
}

func ceilingMembershipDigest(ceiling map[string]struct{}) string {
	keys := make([]string, 0, len(ceiling))
	for key := range ceiling {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	hasher := sha256.New()
	var size [8]byte
	for _, key := range keys {
		binary.BigEndian.PutUint64(size[:], uint64(len(key)))
		_, _ = hasher.Write(size[:])
		_, _ = hasher.Write([]byte(key))
	}
	return fmt.Sprintf("%x", hasher.Sum(nil))
}

func validateBaselineMembership(baseline map[string]struct{}, ceiling map[string]struct{}) error {
	added := make([]string, 0)
	for key := range baseline {
		if _, ok := ceiling[key]; !ok {
			added = append(added, strings.ReplaceAll(key, "\x00", ":"))
		}
	}
	if len(added) == 0 {
		return nil
	}
	sort.Strings(added)
	return fmt.Errorf("baseline contains %d reference(s) outside the frozen initial-debt ceiling: %s", len(added), strings.Join(added, ", "))
}

func validateBaselineUpdate(unresolved []reference, baseline map[string]struct{}) error {
	newRefs := difference(unresolved, baseline)
	if len(newRefs) == 0 {
		return nil
	}
	values := make([]string, 0, len(newRefs))
	for _, ref := range newRefs {
		value := ref.Value
		if ref.Kind == referenceKindFlag {
			value = baselineFlagValue(ref.Command, value)
		}
		values = append(values, ref.Document+":"+value)
	}
	return fmt.Errorf("baseline update would add %d unresolved reference(s): %s", len(newRefs), strings.Join(values, ", "))
}

func scanDocs(root string) (refs []reference, counts scanCounts, resultErr error) {
	docsRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, counts, fmt.Errorf("open docs root: %w", err)
	}
	defer func() {
		if closeErr := docsRoot.Close(); closeErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("close docs root: %w", closeErr)
		}
	}()
	info, err := docsRoot.Stat(".")
	if err != nil {
		return nil, counts, fmt.Errorf("stat opened docs root: %w", err)
	}
	if !info.IsDir() {
		return nil, counts, fmt.Errorf("docs root is not a directory: %s", root)
	}

	refs = []reference{}
	err = fs.WalkDir(docsRoot.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || strings.ToLower(filepath.Ext(path)) != ".md" {
			return nil
		}
		content, err := docsRoot.ReadFile(path)
		if err != nil {
			return err
		}
		pageRefs, pageCounts := scanMarkdown(filepath.ToSlash(path), string(content))
		refs = append(refs, pageRefs...)
		counts.AttributedSegments += pageCounts.AttributedSegments
		counts.SkippedLines += pageCounts.SkippedLines
		return nil
	})
	if err != nil {
		return nil, counts, fmt.Errorf("scan docs: %w", err)
	}
	refs = uniqueReferences(refs)
	sortReferences(refs)
	return refs, counts, nil
}

func unresolvedReferences(refs []reference, knownFlags map[string]map[string]struct{}) []reference {
	registry := envregistry.Default()
	out := []reference{}
	for _, ref := range refs {
		known := false
		switch ref.Kind {
		case referenceKindEnv:
			known = registry.Covers(ref.Value)
		case referenceKindFlag:
			if isRetiredSatelliteCLICommand(ref.Command, knownFlags) {
				known = true
				break
			}
			ref.Command, known = commandFlagTruth(ref.Command, ref.Value, knownFlags)
		}
		if !known {
			out = append(out, ref)
		}
	}
	return uniqueReferences(out)
}

func commandFlagTruth(command string, flag string, truth map[string]map[string]struct{}) (string, bool) {
	if command == "" {
		_, ok := truth[command][flag]
		return command, ok
	}
	parts := strings.Split(command, "/")
	matched := ""
	for index := range parts {
		candidate := strings.Join(parts[:index+1], "/")
		if _, ok := truth[candidate]; !ok {
			if index == 0 || hasCommandChildren(matched, truth) {
				return command, false
			}
			break
		}
		matched = candidate
	}
	flags, ok := truth[matched]
	if !ok {
		return command, false
	}
	_, ok = flags[flag]
	return matched, ok
}

func hasCommandChildren(command string, truth map[string]map[string]struct{}) bool {
	prefix := command + "/"
	for candidate := range truth {
		if strings.HasPrefix(candidate, prefix) {
			return true
		}
	}
	return false
}

func uniqueReferences(refs []reference) []reference {
	seen := map[string]reference{}
	for _, ref := range refs {
		seen[referenceKey(ref)] = ref
	}
	out := make([]reference, 0, len(seen))
	for _, ref := range seen {
		out = append(out, ref)
	}
	sortReferences(out)
	return out
}

func difference(refs []reference, baseline map[string]struct{}) []reference {
	out := []reference{}
	for _, ref := range refs {
		if _, ok := baseline[referenceKey(ref)]; !ok {
			out = append(out, ref)
		}
	}
	return out
}

func readBaseline(path string) (map[string]struct{}, error) {
	baseline := map[string]struct{}{}
	file, err := os.Open(path) // #nosec G304 -- explicit verifier baseline path
	if errors.Is(err, os.ErrNotExist) {
		return baseline, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open baseline: %w", err)
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) != 3 || (fields[0] != referenceKindEnv && fields[0] != referenceKindFlag) {
			return nil, fmt.Errorf("baseline malformed at line %d: expected <env|flag> <doc> <comma-separated-values>", line)
		}
		for _, value := range strings.Split(fields[2], ",") {
			if strings.TrimSpace(value) == "" {
				return nil, fmt.Errorf("baseline malformed at line %d: empty reference value", line)
			}
			ref := reference{Kind: fields[0], Document: fields[1]}
			if ref.Kind == referenceKindFlag {
				parts := strings.SplitN(value, "::", 2)
				if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
					return nil, fmt.Errorf("baseline malformed at line %d: flag value must be <command>::<flag>", line)
				}
				ref.Command, ref.Value = parts[0], parts[1]
				if ref.Command == rootCommandBaselineToken {
					ref.Command = ""
				}
			} else {
				ref.Value = value
			}
			baseline[referenceKey(ref)] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}
	return baseline, nil
}

func writeBaseline(path string, refs []reference) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create baseline directory: %w", err)
	}
	file, err := os.Create(path) // #nosec G304 -- explicit verifier baseline path
	if err != nil {
		return fmt.Errorf("create baseline: %w", err)
	}
	defer func() { _ = file.Close() }()
	header := []string{
		"# scripts/baselines/docs-cli-env-refs-baseline.txt",
		"#",
		"# Burn-down baseline for scripts/verify/docs-cli-env-refs.sh (#6023).",
		"# Format: <env|flag> <docs/public-relative-page> <sorted-comma-separated-references>.",
		"# Regenerate with: bash scripts/verify/docs-cli-env-refs.sh -update",
		"# Shrinking is progress; new unregistered references fail the gate.",
		"#",
	}
	for _, line := range header {
		if _, err := fmt.Fprintln(file, line); err != nil {
			return fmt.Errorf("write baseline: %w", err)
		}
	}
	type groupKey struct{ kind, document string }
	groups := map[groupKey][]string{}
	keys := []groupKey{}
	for _, ref := range refs {
		key := groupKey{kind: ref.Kind, document: ref.Document}
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		value := ref.Value
		if ref.Kind == referenceKindFlag {
			value = baselineFlagValue(ref.Command, ref.Value)
		}
		groups[key] = append(groups[key], value)
	}
	for _, key := range keys {
		if _, err := fmt.Fprintf(file, "%s %s %s\n", key.kind, key.document, strings.Join(groups[key], ",")); err != nil {
			return fmt.Errorf("write baseline: %w", err)
		}
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close baseline: %w", err)
	}
	return nil
}

func baselineFlagValue(command string, flag string) string {
	if command == "" {
		command = rootCommandBaselineToken
	}
	return command + "::" + flag
}
