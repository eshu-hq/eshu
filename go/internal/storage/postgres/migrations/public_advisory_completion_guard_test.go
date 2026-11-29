// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"fmt"
	"strings"
	"testing"
)

const (
	publicAdvisoryCompletionGuardMigration     = "260_scanner_public_advisory_completion_guard.sql"
	publicAdvisoryCompletionGuardWhenMigration = "372_scanner_public_advisory_completion_guard_when.sql"
	completionGuardArmsStart                   = "BEGIN\n    IF "
	completionGuardArmsEnd                     = "OR NOT EXISTS ("
	completionGuardWhenStart                   = "\nWHEN ("
	completionGuardWhenEnd                     = ")\nEXECUTE FUNCTION"
	completionGuardWhenHead                    = "CREATE OR REPLACE TRIGGER scanner_public_advisory_completion_guard\n" +
		"BEFORE UPDATE OF status ON public.workflow_work_items\nFOR EACH ROW\nWHEN ("
	completionGuardExecuteTarget = "EXECUTEFUNCTIONeshu_security.guard_public_advisory_completion_v1();"
)

// stripSpace removes every whitespace rune, so layout never decides a match.
func stripSpace(text string) string {
	return strings.Join(strings.Fields(text), "")
}

// stripLineComments drops the "--" comment lines of a migration and keeps
// its statements.
func stripLineComments(text string) string {
	var code strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			code.WriteString(line)
		}
	}
	return code.String()
}

func between(text, start, end string) (string, bool) {
	from := strings.Index(text, start)
	if from < 0 {
		return "", false
	}
	from += len(start)
	to := strings.Index(text[from:], end)
	if to < 0 {
		return "", false
	}
	return text[from : from+to], true
}

// completionGuardWhenProblems reports how the 372 trigger fails to be the
// exact three-valued complement of the 260 guard's three column tests. The
// function returns NEW unread when any of those tests is TRUE, so the WHEN
// clause must be "(arms) IS NOT TRUE": NULL and FALSE both still enter the
// function, as they did before. The migration must hold only that trigger.
func completionGuardWhenProblems(guardSQL, whenSQL string) []string {
	var problems []string
	arms, ok := between(guardSQL, completionGuardArmsStart, completionGuardArmsEnd)
	if !ok {
		return []string{"260 guard: column tests not found between the first IF and the registrations NOT EXISTS"}
	}
	code := stripLineComments(whenSQL)
	when, ok := between(code, completionGuardWhenStart, completionGuardWhenEnd)
	if !ok {
		problems = append(problems, "372: no WHEN clause before EXECUTE FUNCTION")
	} else if got, want := stripSpace(when), "("+stripSpace(arms)+")ISNOTTRUE"; got != want {
		problems = append(problems, "372 WHEN "+got+" is not the complement "+want)
	}
	if count := strings.Count(code, ";"); count != 1 {
		problems = append(problems, fmt.Sprintf("372 holds %d statements, want exactly one", count))
	}
	if !strings.Contains(code, completionGuardWhenHead) {
		problems = append(problems, "372 does not open with the BEFORE UPDATE OF status FOR EACH ROW trigger on public.workflow_work_items")
	}
	if !strings.HasSuffix(stripSpace(code), completionGuardExecuteTarget) ||
		!strings.HasSuffix(stripSpace(guardSQL), completionGuardExecuteTarget) {
		problems = append(problems, "372 and 260 do not both end by executing eshu_security.guard_public_advisory_completion_v1()")
	}
	upper := strings.ToUpper(code)
	for _, forbidden := range []string{"CREATE OR REPLACE FUNCTION", "CREATE FUNCTION", "DROP ", "ALTER ", "GRANT ", "REVOKE "} {
		if strings.Contains(upper, forbidden) {
			problems = append(problems, "372 contains "+strings.TrimSpace(forbidden))
		}
	}
	return problems
}

// TestPublicAdvisoryCompletionGuardWhenComplementsTheGuardColumnTests pins
// migration 372 to the shipped 260 guard: its WHEN clause is derived from the
// function's own column tests, so the trigger skips exactly the updates the
// function returns NEW for without reading anything, and every update the
// function acts on still reaches it (#11800). Each mutant must be caught.
func TestPublicAdvisoryCompletionGuardWhenComplementsTheGuardColumnTests(t *testing.T) {
	t.Parallel()
	guard := migrationSQL(t, publicAdvisoryCompletionGuardMigration)
	when := migrationSQL(t, publicAdvisoryCompletionGuardWhenMigration)
	if problems := completionGuardWhenProblems(guard, when); len(problems) != 0 {
		t.Fatalf("shipped 372 against 260: %q", problems)
	}

	mustReplace := func(t *testing.T, text, old, replacement string) string {
		t.Helper()
		if strings.Count(text, old) != 1 {
			t.Fatalf("mutant anchor %q occurs %d times, want once", old, strings.Count(text, old))
		}
		return strings.Replace(text, old, replacement, 1)
	}
	mutants := map[string]func(t *testing.T) (string, string){
		"one arm dropped": func(t *testing.T) (string, string) {
			return guard, mustReplace(t, when, "OR OLD.status = 'completed'", "")
		},
		"IS FALSE instead of IS NOT TRUE": func(t *testing.T) (string, string) {
			return guard, mustReplace(t, when, ") IS NOT TRUE)", ") IS FALSE)")
		},
		"positive rewrite": func(t *testing.T) (string, string) {
			w, _ := between(stripLineComments(when), completionGuardWhenStart, completionGuardWhenEnd)
			return guard, mustReplace(t, when, w, "NEW.status = 'completed' AND OLD.status <> 'completed'\n"+
				"       AND OLD.collector_kind = 'vulnerability_intelligence'")
		},
		"AFTER instead of BEFORE": func(t *testing.T) (string, string) {
			return guard, mustReplace(t, when, "\nBEFORE UPDATE OF status", "\nAFTER UPDATE OF status")
		},
		"added function replace": func(t *testing.T) (string, string) {
			return guard, "CREATE OR REPLACE FUNCTION eshu_security.guard_public_advisory_completion_v1()\n" +
				"RETURNS TRIGGER LANGUAGE sql AS 'SELECT NULL';\n" + when
		},
		"guard gains a column test": func(t *testing.T) (string, string) {
			return mustReplace(t, guard, "OLD.status='completed'\n", "OLD.status='completed' OR NEW.scope_id<>OLD.scope_id\n"), when
		},
	}
	for name, mutate := range mutants {
		t.Run(name, func(t *testing.T) {
			if problems := completionGuardWhenProblems(mutate(t)); len(problems) == 0 {
				t.Fatalf("mutant %q passed the complement check", name)
			}
		})
	}
}

// TestPublicAdvisoryCompletionGuardWhenMigrationIsPublicOnly pins 372 as
// PublicOnly: it binds an eshu_security function that an isolated-schema
// bootstrap never installs.
func TestPublicAdvisoryCompletionGuardWhenMigrationIsPublicOnly(t *testing.T) {
	t.Parallel()
	for _, def := range BootstrapDefinitions() {
		if strings.HasSuffix(def.Path, "/"+publicAdvisoryCompletionGuardWhenMigration) {
			if !def.PublicOnly {
				t.Fatalf("%s PublicOnly = false, want true", def.Path)
			}
			return
		}
	}
	t.Fatalf("migration %s is not embedded", publicAdvisoryCompletionGuardWhenMigration)
}
