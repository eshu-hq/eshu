// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// The docs-cli-env-refs decoded-step contract (#12118). The registry row
// claims a blocking pre-pr runner: its local.command and the one CI step in
// static-contract-gates.yml both run scripts/verify-docs-cli-env-refs.sh.
// That claim is false the moment the step or its job gains a guard key, so
// the decoded workflow must show the step un-neutered.
const (
	docsCLIEnvRefsGateID   = "docs-cli-env-refs"
	docsCLIEnvRefsWorkflow = "static-contract-gates.yml"
	docsCLIEnvRefsJobKey   = "gate"
	docsCLIEnvRefsStepName = "Verify docs CLI/env refs gate"
	docsCLIEnvRefsRun      = "bash scripts/verify-docs-cli-env-refs.sh"
	// docsCLIEnvRefsJobIf is the one legitimate job-level guard: the
	// plan-based selector that runs the serial gate job only when the PR
	// plan selected it. Any other value can skip the job silently.
	docsCLIEnvRefsJobIf = "${{ github.event_name != 'pull_request' || contains(fromJSON(inputs.plan_jobs || '[]'), 'gate') }}"
	// docsCLIEnvRefsJobShell is the one legitimate shell default: the
	// committed workflow sets defaults.run.shell to bash on jobs.gate, and
	// the check REQUIRES that pin (it does not merely vet it when present).
	// Without the job pin, a workflow-level defaults.run.shell governs the
	// step, and any non-bash value at either level replaces the template
	// and can no-op the gate (e.g. 'true {0}' exits 0) while the registry
	// claims a blocking runner.
	docsCLIEnvRefsJobShell = "bash"
	// docsCLIEnvRefsEnvPrefix is the environment namespace
	// scripts/verify-docs-cli-env-refs.sh reads. Any decoded env key in it
	// can retarget the checker, so the check fails closed on the prefix as
	// well as on the enumerated knobs below.
	docsCLIEnvRefsEnvPrefix = "ESHU_DOCS_CLI_ENV_"
)

// docsCLIEnvRefsEnvKnobs is every environment knob
// scripts/verify-docs-cli-env-refs.sh reads (its lines deriving docs_root,
// baseline, ceiling, gocache, eshu_binary, checker_binary, pinned_skipped,
// and min_attributed). Each maps to a go/cmd/docs-cli-env-refs flag
// (-docs-root, -baseline, -baseline-ceiling, -eshu,
// -pinned-skipped-lines, -min-attributed-segments), to the binary that is
// built or run, or to the Go build cache those builds use, so a workflow,
// job, or gate-step `env:` naming any of them can point the gate at an
// empty docs root with zeroed floors — or at a stand-in binary — and exit 0
// having checked nothing. Comparison is case-insensitive, matching how the
// decoded mapping keys are compared everywhere else in this check.
var docsCLIEnvRefsEnvKnobs = []string{
	"ESHU_DOCS_CLI_ENV_DOCS_ROOT",
	"ESHU_DOCS_CLI_ENV_BASELINE_PATH",
	"ESHU_DOCS_CLI_ENV_BASELINE_CEILING_PATH",
	"ESHU_DOCS_CLI_ENV_GOCACHE",
	"ESHU_DOCS_CLI_ENV_ESHU_BINARY",
	"ESHU_DOCS_CLI_ENV_CHECKER_BINARY",
	"ESHU_DOCS_CLI_ENV_PINNED_SKIPPED_LINES",
	"ESHU_DOCS_CLI_ENV_MIN_ATTRIBUTED_SEGMENTS",
}

// docsCLIEnvRefsShellShapingKeys is every environment key that shapes the
// shell GitHub runs the gate step under, rather than the gate script's own
// inputs. A step-, job-, or workflow-level `env:` naming any of them no-ops
// the gate while the registry claims a blocking runner: BASH_ENV (and ENV,
// its sh counterpart) names a file the shell sources before the run command,
// PATH can resolve `bash` or a tool the script calls to a stand-in, and
// LD_PRELOAD/LD_LIBRARY_PATH/SHELLOPTS/BASHOPTS alter the process the
// script runs in. Comparison is case-insensitive on the decoded key, matching
// how every other key in this check is compared.
var docsCLIEnvRefsShellShapingKeys = []string{
	"BASH_ENV",
	"ENV",
	"PATH",
	"LD_PRELOAD",
	"LD_LIBRARY_PATH",
	"SHELLOPTS",
	"BASHOPTS",
}

// decodedEntry is one key/value pair of a decoded YAML mapping. Keys are the
// parser-decoded scalars, so every spelling that decodes to the same key —
// quoted, unicode-escaped, folded, or the explicit `? key` form — arrives as
// the same string. Duplicate keys stay separate entries; a decoded Go map
// would collapse them last-wins and hide a duplicated `run:` or `if:`.
type decodedEntry struct {
	key   string
	value *yaml.Node
}

// checkDocsCLIEnvRefsStep is drift check 18: the docs-cli-env-refs gate step
// must be present and un-neutered in the DECODED static-contract workflow.
//
// Two rounds of shell line-regex guards failed this contract (#12118): each
// new spelling that YAML and GitHub decode to the same key —
// "continue-on-\u0065rror", "\u0069f", the explicit ? key form — bypassed a
// guard matching raw lines while actionlint and PyYAML accepted the
// neutering. This check therefore asserts on the parsed structure only:
//
//  1. The workflow (root) defaults.run.shell, when present, decodes to
//     docsCLIEnvRefsJobShell. A job pin overrides a workflow default in
//     GitHub's precedence, but the check fails closed on any non-bash root
//     value anyway: a root no-op template has no legitimate use here and
//     becomes live the moment the job pin is edited away.
//  2. No workflow-level `env` key names a checker knob
//     (docsCLIEnvRefsEnvKnobs, or the docsCLIEnvRefsEnvPrefix namespace)
//     or a shell-shaping key (docsCLIEnvRefsShellShapingKeys).
//  3. jobs.gate has no continue-on-error key (any value — key presence is
//     the violation, matching the "no such key" registry claim).
//  4. jobs.gate has exactly one `if` key, decoding to the plan selector.
//  5. jobs.gate defaults.run.shell is PRESENT and decodes to
//     docsCLIEnvRefsJobShell, so no workflow-level default can take
//     effect: a shell default replaces the template for every step, so a
//     missing pin or any other value neuters the gate.
//  6. No jobs.gate `env` key names a checker knob or a shell-shaping key.
//  7. jobs.gate.steps holds exactly one step whose single run value is the
//     gate command, named docsCLIEnvRefsStepName, with no continue-on-error
//     key, no `if` key, no `shell` key (any value — key presence is
//     the violation: a step-level shell template such as 'true {0}'
//     exits 0 without running the gate command), and no `env` key at all:
//     the step needs none today, so any step-level `env` — a checker knob,
//     a shell-shaping key like BASH_ENV, or anything else — is rejected.
//
// Key comparison is case-insensitive because GitHub treats workflow keys
// case-insensitively. Merge keys (<<) are expanded before inspection so an
// anchored mapping cannot smuggle a guard key past the walk. The check is
// gated on the registry carrying the docs-cli-env-refs gate at all, so the
// synthetic registries in this package's drift fixtures — which have neither
// the gate nor the workflow — are untouched, the same skip-when-absent shape
// as checkTrivySkipDirsParity and checkLeafFilterFreshness.
func checkDocsCLIEnvRefsStep(repoRoot string, reg *Registry) []error {
	var gate *Gate
	for i := range reg.Gates {
		if reg.Gates[i].ID == docsCLIEnvRefsGateID {
			gate = &reg.Gates[i]
			break
		}
	}
	if gate == nil {
		return nil
	}
	fail := func(format string, args ...any) []error {
		return []error{fmt.Errorf("drift: docs-cli-env-refs static-contract: "+format, args...)}
	}
	if filepath.Base(gate.CI.Workflow) != docsCLIEnvRefsWorkflow {
		return fail("gate ci.workflow is %q, want %q; the decoded step contract lives in that workflow",
			gate.CI.Workflow, docsCLIEnvRefsWorkflow)
	}

	wfPath := filepath.Join(repoRoot, ".github", "workflows", docsCLIEnvRefsWorkflow)
	raw, err := os.ReadFile(wfPath) // #nosec G304 -- constant filename under the checked-out root
	if err != nil {
		return fail("read %s: %w", wfPath, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fail("parse %s: %w", wfPath, err)
	}

	root, err := decodedMapping(&doc)
	if err != nil {
		return fail("%v", err)
	}
	jobsNode, err := decodedSingle(root, "jobs")
	if err != nil {
		return fail("%v", err)
	}
	jobs, err := decodedMapping(jobsNode)
	if err != nil {
		return fail("jobs: %v", err)
	}
	jobNode, err := decodedSingle(jobs, docsCLIEnvRefsJobKey)
	if err != nil {
		return fail("%v", err)
	}
	job, err := decodedMapping(jobNode)
	if err != nil {
		return fail("jobs.%s: %v", docsCLIEnvRefsJobKey, err)
	}

	var errs []error
	for _, got := range decodedDefaultsShells(root) {
		if got != docsCLIEnvRefsJobShell {
			errs = append(errs, fail("workflow defaults.run.shell is %q, want %q; "+
				"a workflow shell default replaces the template for every step without its own "+
				"pin and can no-op the gate while the registry claims a blocking runner",
				got, docsCLIEnvRefsJobShell)...)
		}
	}
	errs = append(errs, docsCLIEnvRefsEnvErrors(root, "workflow", fail)...)
	if len(decodedValues(job, "continue-on-error")) > 0 {
		errs = append(errs, fail("jobs.%s must not set continue-on-error: "+
			"a failing gate would stay green while the registry claims a blocking runner",
			docsCLIEnvRefsJobKey)...)
	}
	ifs := decodedValues(job, "if")
	switch {
	case len(ifs) != 1:
		errs = append(errs, fail("jobs.%s must carry exactly one if guard (the plan selector), found %d",
			docsCLIEnvRefsJobKey, len(ifs))...)
	default:
		got, ok := decodedScalar(ifs[0])
		if !ok || strings.TrimSpace(got) != docsCLIEnvRefsJobIf {
			errs = append(errs, fail("jobs.%s if guard is %q, want the plan selector %q; "+
				"a changed guard can skip the gate while the registry claims a blocking runner",
				docsCLIEnvRefsJobKey, got, docsCLIEnvRefsJobIf)...)
		}
	}
	jobShells := decodedDefaultsShells(job)
	if len(jobShells) == 0 {
		errs = append(errs, fail("jobs.%s must carry defaults.run.shell pinned to %q; "+
			"without the job pin a workflow-level shell default governs the gate step "+
			"and can no-op it while the registry claims a blocking runner",
			docsCLIEnvRefsJobKey, docsCLIEnvRefsJobShell)...)
	}
	for _, got := range jobShells {
		if got != docsCLIEnvRefsJobShell {
			errs = append(errs, fail("jobs.%s defaults.run.shell is %q, want %q; "+
				"a job shell default replaces the template for every step and can no-op "+
				"the gate while the registry claims a blocking runner",
				docsCLIEnvRefsJobKey, got, docsCLIEnvRefsJobShell)...)
		}
	}
	errs = append(errs, docsCLIEnvRefsEnvErrors(job, "jobs."+docsCLIEnvRefsJobKey, fail)...)

	stepsNode, err := decodedSingle(job, "steps")
	if err != nil {
		return append(errs, fail("%v", err)...)
	}
	stepsNode = resolveAlias(stepsNode)
	if stepsNode == nil || stepsNode.Kind != yaml.SequenceNode {
		return append(errs, fail("jobs.%s steps is not a sequence", docsCLIEnvRefsJobKey)...)
	}

	type candidate struct {
		entries []decodedEntry
		runs    []*yaml.Node
	}
	var candidates []candidate
	for _, stepNode := range stepsNode.Content {
		entries, err := decodedMapping(stepNode)
		if err != nil {
			// A step that is not a mapping cannot be the gate step; other
			// checks own malformed-step reporting.
			continue
		}
		runs := decodedValues(entries, "run")
		for _, run := range runs {
			if got, ok := decodedScalar(run); ok && strings.TrimSpace(got) == docsCLIEnvRefsRun {
				candidates = append(candidates, candidate{entries: entries, runs: runs})
				break
			}
		}
	}
	if len(candidates) != 1 {
		return append(errs, fail("jobs.%s must hold exactly one step running %q, found %d",
			docsCLIEnvRefsJobKey, docsCLIEnvRefsRun, len(candidates))...)
	}
	step := candidates[0]
	if len(step.runs) != 1 {
		errs = append(errs, fail("the gate step carries %d run keys; a duplicate run can shadow the gate command",
			len(step.runs))...)
	}
	names := decodedValues(step.entries, "name")
	if len(names) != 1 {
		errs = append(errs, fail("the gate step must carry exactly one name key, found %d", len(names))...)
	} else if got, ok := decodedScalar(names[0]); !ok || got != docsCLIEnvRefsStepName {
		errs = append(errs, fail("the gate step is named %q, want %q", got, docsCLIEnvRefsStepName)...)
	}
	if len(decodedValues(step.entries, "continue-on-error")) > 0 {
		errs = append(errs, fail("the gate step must not set continue-on-error: "+
			"a failing gate would stay green while the registry claims a blocking runner")...)
	}
	if len(decodedValues(step.entries, "if")) > 0 {
		errs = append(errs, fail("the gate step must not carry an if guard: "+
			"a skipped gate would stay green while the registry claims a blocking runner")...)
	}
	if len(decodedValues(step.entries, "shell")) > 0 {
		errs = append(errs, fail("the gate step must not set shell: "+
			"a step-level shell template replaces the runner for that step and can no-op "+
			"the gate (e.g. 'true {0}' exits 0) while the registry claims a blocking runner")...)
	}
	errs = append(errs, docsCLIEnvRefsStepEnvErrors(step.entries, fail)...)
	return errs
}

// decodedDefaultsShells returns every trimmed defaults.run.shell scalar in a
// decoded mapping (a non-scalar shell reports as "", which no caller accepts
// as the pinned value). A non-mapping defaults or run block carries no shell;
// GitHub rejects it before any step runs.
func decodedDefaultsShells(entries []decodedEntry) []string {
	var shells []string
	for _, defaultsNode := range decodedValues(entries, "defaults") {
		defEntries, err := decodedMapping(defaultsNode)
		if err != nil {
			continue
		}
		for _, runNode := range decodedValues(defEntries, "run") {
			runEntries, err := decodedMapping(runNode)
			if err != nil {
				continue
			}
			for _, shellNode := range decodedValues(runEntries, "shell") {
				got, _ := decodedScalar(shellNode)
				shells = append(shells, strings.TrimSpace(got))
			}
		}
	}
	return shells
}

// docsCLIEnvRefsEnvErrors rejects every decoded `env` key in entries that
// names a checker knob (docsCLIEnvRefsEnvKnobs or the
// docsCLIEnvRefsEnvPrefix namespace) or a shell-shaping key
// (docsCLIEnvRefsShellShapingKeys), compared case-insensitively on the
// decoded key so quoted and unicode-escaped spellings cannot slip past.
// Scope names the workflow level in the error. Unrelated env keys pass: the
// committed workflow legitimately sets CGO_CFLAGS at the root and
// GOTOOLCHAIN/GOCACHE/GOMODCACHE on the job.
func docsCLIEnvRefsEnvErrors(entries []decodedEntry, scope string, fail func(string, ...any) []error) []error {
	var errs []error
	for _, envNode := range decodedValues(entries, "env") {
		envEntries, err := decodedMapping(envNode)
		if err != nil {
			continue
		}
		for _, entry := range envEntries {
			switch {
			case docsCLIEnvRefsIsEnvKnob(entry.key):
				errs = append(errs, fail("%s env must not set %s: "+
					"the gate script reads it to choose what the checker scans or runs, so it can "+
					"make the gate check nothing and exit 0 while the registry claims a blocking runner",
					scope, entry.key)...)
			case docsCLIEnvRefsIsShellShapingKey(entry.key):
				errs = append(errs, fail("%s env must not set %s: "+
					"it shapes the shell the gate step runs under (sourced prelude, hijacked "+
					"PATH, preloaded library, or option set), so it can "+
					"make the gate check nothing and exit 0 while the registry claims a blocking runner",
					scope, entry.key)...)
			}
		}
	}
	return errs
}

// docsCLIEnvRefsStepEnvErrors rejects ANY decoded `env` key on the gate
// step. The step needs no environment of its own today — the committed
// workflow carries none on it — so there is no legitimate key to allowlist,
// and any step-level `env` (a checker knob, a shell-shaping key like
// BASH_ENV, or anything else) is a neutering until proven otherwise.
func docsCLIEnvRefsStepEnvErrors(entries []decodedEntry, fail func(string, ...any) []error) []error {
	var errs []error
	for _, envNode := range decodedValues(entries, "env") {
		envEntries, err := decodedMapping(envNode)
		if err != nil {
			continue
		}
		for _, entry := range envEntries {
			errs = append(errs, fail("the gate step must not set env %s: "+
				"the step needs no environment, so any step-level env key can "+
				"no-op the gate (a BASH_ENV prelude, a checker knob, or a stand-in "+
				"binary on PATH) while the registry claims a blocking runner",
				entry.key)...)
		}
	}
	return errs
}

// docsCLIEnvRefsIsShellShapingKey reports whether a decoded env key shapes
// the shell the gate step runs under, by exact case-insensitive match.
func docsCLIEnvRefsIsShellShapingKey(key string) bool {
	key = strings.TrimSpace(key)
	for _, shaping := range docsCLIEnvRefsShellShapingKeys {
		if strings.EqualFold(key, shaping) {
			return true
		}
	}
	return false
}

// docsCLIEnvRefsIsEnvKnob reports whether a decoded env key names the gate
// script's own knobs, by exact case-insensitive match or by the reserved
// ESHU_DOCS_CLI_ENV_ namespace prefix (fail closed on a future knob).
func docsCLIEnvRefsIsEnvKnob(key string) bool {
	key = strings.TrimSpace(key)
	for _, knob := range docsCLIEnvRefsEnvKnobs {
		if strings.EqualFold(key, knob) {
			return true
		}
	}
	return len(key) >= len(docsCLIEnvRefsEnvPrefix) &&
		strings.EqualFold(key[:len(docsCLIEnvRefsEnvPrefix)], docsCLIEnvRefsEnvPrefix)
}

// resolveAlias follows YAML alias nodes to the anchored node they name.
func resolveAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// decodedMapping returns the entries of a mapping node (document nodes are
// unwrapped first), expanding merge keys recursively so keys contributed by
// an anchored mapping are inspected like literal ones.
func decodedMapping(node *yaml.Node) ([]decodedEntry, error) {
	node = resolveAlias(node)
	if node == nil {
		return nil, fmt.Errorf("missing mapping")
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) != 1 {
			return nil, fmt.Errorf("document holds %d roots, want 1", len(node.Content))
		}
		node = resolveAlias(node.Content[0])
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("node is not a mapping")
	}
	var entries []decodedEntry
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		key, ok := decodedScalar(keyNode)
		if !ok {
			return nil, fmt.Errorf("mapping key is not a scalar")
		}
		key = strings.TrimSpace(key)
		if key == "<<" {
			merged, err := decodedMergeEntries(valueNode)
			if err != nil {
				return nil, err
			}
			entries = append(entries, merged...)
			continue
		}
		entries = append(entries, decodedEntry{key: key, value: valueNode})
	}
	return entries, nil
}

// decodedMergeEntries expands a merge-key value: one mapping, or a sequence
// of mappings, each possibly behind an alias.
func decodedMergeEntries(node *yaml.Node) ([]decodedEntry, error) {
	node = resolveAlias(node)
	if node != nil && node.Kind == yaml.SequenceNode {
		var entries []decodedEntry
		for _, item := range node.Content {
			merged, err := decodedMapping(item)
			if err != nil {
				return nil, fmt.Errorf("merge key: %w", err)
			}
			entries = append(entries, merged...)
		}
		return entries, nil
	}
	entries, err := decodedMapping(node)
	if err != nil {
		return nil, fmt.Errorf("merge key: %w", err)
	}
	return entries, nil
}

// decodedValues returns every value stored under key, in document order.
// Comparison is case-insensitive: GitHub resolves workflow keys without
// regard to case, so a `Continue-On-Error` key neuters like the lowercase
// spelling.
func decodedValues(entries []decodedEntry, key string) []*yaml.Node {
	var values []*yaml.Node
	for _, entry := range entries {
		if strings.EqualFold(entry.key, key) {
			values = append(values, entry.value)
		}
	}
	return values
}

// decodedSingle returns the one value stored under key, or an error naming
// the key when it is missing or duplicated.
func decodedSingle(entries []decodedEntry, key string) (*yaml.Node, error) {
	values := decodedValues(entries, key)
	if len(values) != 1 {
		return nil, fmt.Errorf("mapping must hold exactly one %q key, found %d", key, len(values))
	}
	return values[0], nil
}

// decodedScalar returns a scalar node's decoded string. Aliases are resolved
// first; non-scalar values report ok=false.
func decodedScalar(node *yaml.Node) (string, bool) {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", false
	}
	return node.Value, true
}
