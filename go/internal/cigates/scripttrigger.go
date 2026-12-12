// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// sourcedScriptRE captures a repo-relative scripts/ path from a shell `source`
// or `.` line. It anchors on the sourcing keyword, so the `# shellcheck
// source=scripts/lib/...` directive that usually sits above such a line is not
// mistaken for an actual dependency.
var sourcedScriptRE = regexp.MustCompile(`(?m)^[ \t]*(?:\.|source)[ \t]+[^\n]*?(scripts/[A-Za-z0-9_./-]+)`)

// pythonImportRE captures the modules a Python line imports at any indent:
// group 1 for "from a import b", group 2 for "import a, b as c". Dotted and
// relative names do not match, and a docstring line shaped like an import is
// a conservative false edge, never a missed one (#9479).
var pythonImportRE = regexp.MustCompile(`(?m)^[ \t]*(?:from[ \t]+([A-Za-z_]\w*)[ \t]+import\b|import[ \t]+([A-Za-z_][\w \t,]*?)[ \t]*(?:#.*)?$)`)

// checkScriptTriggerCoverage reports every gate whose own local script — or a
// script that script sources, at any depth — is not matched by any of that
// gate's triggers.
//
// A gate's triggers decide whether `make pre-pr` selects it for the changed
// paths. When the gate's verifier, its test mirror, or a case file any of
// them sources is not itself among those paths, a PR that changes only that
// file selects nothing: the local lane prints "SKIPPED <gate> — no trigger
// matched changed paths" and the first run of the edited script happens in
// CI. That is the shape this check rules out: CI stays
// authoritative, but must not be the first place a credential-free failure
// appears.
//
// This check has several narrowings, some intentional and some accidental —
// see each item below for which. The list is not a closed count either way;
// do not summarize it as "narrow in N ways" in a comment or commit message. A
// narrowing has been missed twice already (#5762 round 10).
//
//   - It only looks at the scripts/ tokens extractScriptPaths derives from
//     each command, once tokenized. A command with no such token (e.g. "cd go
//     && go vet ./...") is skipped — there is no file whose edit could go
//     unselected.
//   - A command starting with "cd " is skipped by extractScriptPaths BEFORE
//     tokenizing runs at all, not because tokenizing found no scripts/ token
//     — extractScriptPaths returns nil on that prefix unconditionally. Every
//     cd-prefixed command in the registry today carries no bare "scripts/"
//     token after the "cd" (verified: 0 of the registry's 20 cd-prefixed
//     local.command / local.test_command entries), so this coincides with
//     the token-based skip above in practice. This check no longer lets that
//     stay a SILENT trapdoor, though: hiddenScriptsInCdPrefixedCommand below
//     re-tokenizes a cd-prefixed command WITHOUT the skip and reports any
//     "scripts/" word it finds as its own drift error, so a future
//     "cd apps/console && bash scripts/x.sh" is a loud, actionable finding
//     instead of a silent exemption (#5934 review). TestDriftCheck_-
//     CdPrefixedCommandWithScriptsTokenReported pins that reporting;
//     extractScriptPaths itself is unchanged and still returns nil for the
//     command, so anything actually relying on extractScriptPaths elsewhere
//     is unaffected.
//   - CI-only gates (Local == nil) are skipped: no local command means no
//     script to derive.
//   - Three committed gate commands reference a scripts/ file through a
//     relative "../scripts/" token, and extractScriptPaths matches only a
//     leading "scripts/" prefix: heredoc-budget passes
//     "-baseline ../scripts/heredoc-budget-baseline.txt" (#12612),
//     capability-inventory-verify runs
//     "../scripts/lib/capability-stub-satellite.sh" (both in
//     specs/ci-gates.d/gates-04.yaml), and authorization-replay-coverage
//     runs "../scripts/go-test-run-guard.sh"
//     (specs/ci-gates.d/gates-14.yaml). Each lists those files as explicit
//     triggers, so nothing goes unselected today; a new "../scripts/" command
//     needs the same explicit trigger, because nothing here derives it.
//   - sourcedScripts (and therefore the transitive walk below) only resolves
//     a `source`/`.` line whose LITERAL TEXT contains "scripts/". A line that
//     sources a computed or variable path — for example
//     `. "${script_dir}/lib/maturity-drift-guard-language-extensions.sh"` in
//     scripts/verify-maturity-drift-guard.sh — is invisible to the walk, at
//     any depth: sourcedScriptRE never matches it, so the walk cannot find
//     the file to check it against. Measured this session by walking every
//     script reachable from a gate's own local.command/local.test_command (as
//     this check itself does) and counting `source`/`.` lines with and
//     without literal "scripts/" text in the target: 37 unresolved lines
//     against 27 resolved, across 131 reachable scripts. (Not cited as a
//     runnable command here — the throwaway test that produced it is not
//     committed, and a reader running a `-run` filter that matches nothing
//     gets a silently passing `ok`, which is the exact false-green shape
//     #5762 exists to remove.) Counting only the lines in a gate's OWN entry
//     script — the file its local.command or local.test_command names
//     directly, NOT the case libs that file transitively sources — 11 such
//     lines name a lib this way, reached by 7 gates:
//     parser-relationship-kit, operator-dashboard and maturity-drift-guard
//     (one line each), telemetry-coverage (two), and three gates reached
//     through shared test harnesses — scripts/test-verify-golden-corpus-gate.sh
//     carries five as the local.test_command of both golden-corpus-gate rows
//     (the mirror exercises the same script through its
//     TestGoldenCorpusMirrorContract go test since #10988, so it contributes
//     no direct pair), and scripts/test-verify-ifa-fault-injection.sh carries
//     one. That sharing is why 11 distinct lines make 16 gate-line pairs.
//     All 16 pairs resolve to
//     a file that is independently an explicit trigger on that gate (verified
//     against specs/ci-gates.v1.yaml), so no gate is false-green from this
//     gap today. The other 26 of the 37 sit in transitively-sourced case
//     libs and split two ways, neither of them a majority: 11 are `. "$1"`
//     dispatch, which names no fixed target to check, and 15 name a lib
//     through a variable (timing_lib eight times, collector_settle_lib six,
//     demotion_lib once). 14 of those 15 inherit the variable from an
//     ancestor file instead of assigning it locally, so resolving them needs
//     cross-file dataflow, not just a wider regex. All three of those libs
//     are themselves matched by the scripts/lib/golden-corpus-*.sh trigger on
//     both gates that reach them, so the remainder is not false-green either.
//     The gap is real, not hypothetical, and this delta does not close it:
//     widening sourcedScriptRE to resolve computed paths is a separate
//     change.
//     TestDriftCheck_VariableSourcedFileNotResolved pins the boundary with an
//     uncovered `${script_dir}`-sourced lib that produces 0 check-8 errors.
//   - A Python file's imports are walked too (pythonImports, #9479): a module
//     resolves to a scripts/ file beside the importer or in scripts/lib. Not
//     seen: relative and dotted imports, a module loaded by path (importlib's
//     spec_from_file_location, import_module, __import__), and a script
//     launched by subprocess through a computed path such as
//     LIB / "live_postgres_readiness_results.py". That last class is why the
//     shard-mirror gate declares results.py's imports by hand. On landing the
//     walk reported 10 drift errors covering 7 unique gate-and-file pairs.
//   - It does NOT check the reverse direction. A trigger matching no file on
//     disk is a separate concern, and a gate is free to declare triggers well
//     beyond its own scripts.
//   - The walk follows `source`/`.` edges only. When a gate's local.command is
//     a wrapper (scripts/dev/precommit-go.sh) that EXECUTES another
//     scripts/*.sh directly instead of sourcing it, that execution is
//     invisible here — sourcedScriptRE never matches an execution line, only
//     a `source`/`.` one (#5934 review, codex). This is real, not
//     hypothetical: audited every scripts/dev/precommit-go.sh subcommand a
//     gate's local.command invokes against the committed registry this
//     session and found two instances where the wrapper directly execs a
//     script neither its own triggers nor the sourcing walk could see —
//     perf-evidence's "perf-evidence)" case execs
//     scripts/verify-performance-evidence.sh, and (until the nancy gate's
//     deletion in #10989) nancy's "nancy)" case execed
//     scripts/dev/nancy-local.sh. Both were closed the same way this
//     package always closes a check-8 finding: by adding the delegated script
//     as an explicit trigger on its gate (specs/ci-gates.v1.yaml), not by
//     teaching the walk to parse a wrapper's dispatch logic. A general
//     "does this wrapper execute that script" parser has the same unsound
//     shape the trivyskipdirs.go narrowings in this package's README.md spent
//     three review rounds discovering wasn't worth it: a wrapper can dispatch
//     through a case statement, a lookup table, or a computed path, and no
//     regex distinguishes a real invocation from a mention in a comment or
//     error string reliably. The check remains blind to a THIRD such instance
//     until it is found the same way — by reading the wrapper, not by
//     trusting this list is exhaustive.
//
// Within those narrowings, sourcing IS followed transitively, with a visited
// set so a sourcing cycle cannot hang the walk — no script in this repo
// sources one that sources it back today, but the walk must stay safe if that
// changes. golden-corpus-lock-cases.sh is the real transitivity case:
// scripts/test-verify-golden-corpus-gate.sh sources it directly, and it in
// turn sources golden-corpus-lock-parse-cases.sh and
// golden-corpus-lock-race-cases.sh, neither of which the gate's local.command
// names directly. Both are resolved (their source lines carry the literal
// "scripts/" text) and are checked exactly like a directly sourced file once
// the walk reaches them.
func checkScriptTriggerCoverage(repoRoot string, reg *Registry) []error {
	var errs []error
	for _, g := range reg.Gates {
		if g.Local == nil {
			continue
		}
		for _, c := range []struct{ field, command string }{
			{"local.command", g.Local.Command},
			{"local.test_command", g.Local.TestCommand},
		} {
			if c.command == "" {
				continue
			}
			for _, hidden := range hiddenScriptsInCdPrefixedCommand(c.command) {
				errs = append(errs, fmt.Errorf(
					"drift: gate %q %s (%q) is cd-prefixed and tokenizes to %q, a scripts/ path "+
						"extractScriptPaths never inspects because of the cd-prefix skip; add %q as an "+
						"explicit trigger of this gate (or widen extractScriptPaths) before relying on it",
					g.ID, c.field, c.command, hidden, hidden,
				))
			}
			for _, script := range extractScriptPaths(c.command) {
				if !anyTriggerMatches(g.Triggers, script) {
					errs = append(errs, fmt.Errorf(
						"drift: gate %q %s runs %q but no trigger of that gate matches it (triggers: %v); "+
							"a PR editing only that script would not select the gate locally and would first fail in CI",
						g.ID, c.field, script, g.Triggers,
					))
				}
				for _, sourced := range allSourcedScripts(repoRoot, script) {
					if anyTriggerMatches(g.Triggers, sourced) {
						continue
					}
					errs = append(errs, fmt.Errorf(
						"drift: gate %q %s (%s) %s %q but no trigger of that gate matches it (triggers: %v); "+
							"a PR editing only that sourced file would not select the gate locally and would first fail in CI",
						g.ID, c.field, script, edgeVerb(sourced), sourced, g.Triggers,
					))
				}
			}
		}
	}
	return errs
}

// allSourcedScripts returns the sorted, repo-relative scripts/ paths reachable
// from script by following `source`/`.` lines transitively. It walks with a
// visited set keyed on every script seen, starting with script itself, so a
// sourcing cycle cannot loop forever — no script in this repo sources one that
// sources it back today, but the walk must not hang if that changes. script
// itself is never in the result; only what it (transitively) sources is.
func allSourcedScripts(repoRoot, script string) []string {
	visited := map[string]struct{}{script: {}}
	found := make(map[string]struct{})
	queue := []string{script}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, sourced := range append(sourcedScripts(repoRoot, cur), pythonImports(repoRoot, cur)...) {
			if _, ok := visited[sourced]; ok {
				continue
			}
			visited[sourced] = struct{}{}
			found[sourced] = struct{}{}
			queue = append(queue, sourced)
		}
	}
	out := make([]string, 0, len(found))
	for p := range found {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// sourcedScripts returns the sorted, repo-relative scripts/ paths that script
// itself sources, one level deep. allSourcedScripts calls this once per
// script discovered to build the full transitive closure. An unreadable
// script yields no paths: its absence is already reported by Validate's
// on-disk check, and double-reporting it here would bury the real finding.
func sourcedScripts(repoRoot, script string) []string {
	// script is a regex capture from a shell `source`/`.` line (sourcedScriptRE
	// above), not a value the committed registry itself controls -- its
	// character class allows "." and "/" after the literal "scripts/" prefix,
	// so a source line such as "source scripts/../../../etc/passwd" captures
	// a script argument that filepath.Join cleans to a path OUTSIDE repoRoot.
	// Reject that before opening anything: an escaping path is never a real
	// in-repo script, so it is treated the same as an unreadable one (#5934
	// review).
	raw, ok := readInRepo(repoRoot, script)
	if !ok {
		return nil
	}
	seen := make(map[string]struct{})
	for _, m := range sourcedScriptRE.FindAllSubmatch(raw, -1) {
		seen[string(m[1])] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// inRepo joins repoRoot and rel, refusing a path that cleans to outside
// repoRoot.
func inRepo(repoRoot, rel string) (string, bool) {
	full := filepath.Join(repoRoot, rel)
	root := filepath.Clean(repoRoot)
	if full != root && !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}

// readInRepo reads repoRoot/rel. An escaping or unreadable path reports false.
func readInRepo(repoRoot, rel string) ([]byte, bool) {
	full, ok := inRepo(repoRoot, rel)
	if !ok {
		return nil, false
	}
	raw, err := os.ReadFile(full) // #nosec G304 -- inRepo confirmed full resolves within repoRoot
	return raw, err == nil
}

// existsInRepo reports whether repoRoot/rel is a file inside repoRoot, with a
// stat rather than a read.
func existsInRepo(repoRoot, rel string) bool {
	full, ok := inRepo(repoRoot, rel)
	if !ok {
		return false
	}
	info, err := os.Stat(full)
	return err == nil && !info.IsDir()
}

// pythonImports returns the sorted scripts/ modules a .py script imports, one
// level deep. A module resolves to <importer dir>/<name>.py, then
// scripts/lib/<name>.py, the sys.path the repo's test mirrors set; a name with
// neither file (stdlib, third party) adds no edge.
func pythonImports(repoRoot, script string) []string {
	if !strings.HasSuffix(script, ".py") {
		return nil
	}
	raw, ok := readInRepo(repoRoot, script)
	if !ok {
		return nil
	}
	seen := make(map[string]struct{})
	for _, m := range pythonImportRE.FindAllSubmatch(raw, -1) {
		names := []string{string(m[1])}
		if len(m[2]) > 0 {
			names = strings.Split(string(m[2]), ",")
		}
		for _, name := range names {
			if fields := strings.Fields(name); len(fields) > 0 {
				for _, dir := range []string{filepath.ToSlash(filepath.Dir(script)), "scripts/lib"} {
					rel := dir + "/" + fields[0] + ".py"
					if existsInRepo(repoRoot, rel) {
						seen[rel] = struct{}{}
						break
					}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// edgeVerb names how a walked dependency is reached in a drift message.
func edgeVerb(path string) string {
	if strings.HasSuffix(path, ".py") {
		return "imports"
	}
	return "sources"
}

// hiddenScriptsInCdPrefixedCommand returns every "scripts/"-prefixed word in
// a "cd "-prefixed command, the exact set extractScriptPaths (validate.go)
// unconditionally skips before it ever tokenizes such a command. That skip is
// intentional there (a word after "cd" is not confidently repo-root-relative,
// see extractScriptPaths' doc comment), but it must not also be silent here:
// nothing in the registry has such a token today, so this reports zero errors
// now, but the moment one is added it becomes a loud, actionable finding
// instead of a trapdoor check 8 quietly reproduces (#5934 review).
func hiddenScriptsInCdPrefixedCommand(command string) []string {
	trimmed := strings.TrimSpace(command)
	if !strings.HasPrefix(trimmed, "cd ") {
		return nil
	}
	var out []string
	for _, w := range strings.Fields(trimmed) {
		if strings.HasPrefix(w, "scripts/") {
			out = append(out, w)
		}
	}
	return out
}

// anyTriggerMatches reports whether path matches at least one trigger glob.
func anyTriggerMatches(triggers []string, path string) bool {
	for _, t := range triggers {
		if MatchGlob(t, path) {
			return true
		}
	}
	return false
}
