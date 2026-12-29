// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"fmt"
	"strings"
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
	if !containsSQLForTest(code, completionGuardWhenHead) {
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
