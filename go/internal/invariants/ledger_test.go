// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"strings"
)

const (
	ledgerPath = "specs/agents-invariant-audit/ledger.tsv"
	banTest    = "gotest:go/internal/invariants.TestImportBans"
	fileScoped = "file-scoped ban"
	// exemptList precedes the exempt file names of a file-scoped row.
	exemptList     = "; exempt: "
	exceptionsPath = "specs/agents-invariant-audit/exceptions.tsv"
)

// Ledger columns, in the order scripts/lib/agents_audit/ledger.py writes them.
const (
	colKind        = 0
	colID          = 1
	colFile        = 2
	colSubject     = 4
	colTarget      = 5
	colDisposition = 8
	colDetail      = 9
	columns        = 11
)

// ban is one import rule of the ledger: no package under subject may import
// anything under target.
type ban struct {
	id, file, subject, target string
	excepted                  map[hit]bool
}

type ledger struct {
	bans       []ban
	gone       []ban
	members    map[string][]string
	depguard   []citedRule
	documented []citation
}

// parseLedger returns the import bans this package enforces and the member
// directories of each structural rule, keyed by rule id.
//
// Rows the compiler or depguard already enforce are checked here too: if the
// import that made a cycle goes away, the ban must not silently lapse.
// parseLedger returns what this package enforces: the import bans, the member
// directories of each structural rule keyed by rule id, and the rows whose
// disposition only holds while the tree stays as it was when they were derived.
//
// Rows the compiler or depguard already enforce are checked here too: if the
// import that made a cycle goes away, the ban must not silently lapse.
func parseLedger(text string) (ledger, error) {
	parsed := ledger{members: map[string][]string{}}
	for number, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != columns {
			return ledger{}, fmt.Errorf("ledger line %d: %d columns, want %d", number+1, len(cols), columns)
		}
		disposition := cols[colDisposition]
		row := ban{id: cols[colID], file: cols[colFile], subject: cols[colSubject], target: cols[colTarget]}
		if path, ok := strings.CutPrefix(disposition, "documented:"); ok {
			path, _, _ = strings.Cut(path, ":")
			parsed.documented = append(parsed.documented, citation{id: row.id, path: path, phrase: cols[colDetail]})
		}
		switch cols[colKind] {
		case "member":
			parsed.members[row.id] = append(parsed.members[row.id], row.subject)
		case "import":
			if disposition == "gone" {
				parsed.gone = append(parsed.gone, row)
				continue
			}
			// A file-scoped depguard rule lists exempt files, which a
			// package pair cannot express; depguardProblems guards those.
			scoped := strings.HasPrefix(cols[colDetail], fileScoped)
			if rule, ok := strings.CutPrefix(disposition, "depguard:"); ok {
				_, exempt, _ := strings.Cut(cols[colDetail], exemptList)
				cited := citedRule{id: row.id, rule: rule, subject: row.subject, target: row.target, fileScoped: scoped}
				if scoped && exempt != "none" {
					cited.exempt = strings.Fields(exempt)
				}
				parsed.depguard = append(parsed.depguard, cited)
			}
			enforced := disposition == banTest || disposition == "compiler-cycle" ||
				strings.HasPrefix(disposition, "depguard:")
			if enforced && !scoped {
				parsed.bans = append(parsed.bans, row)
			}
		}
	}
	return parsed, nil
}

// parseExceptions returns the excepted pairs of each rule id. The audit
// script validates their basis and evidence.
func parseExceptions(text string) (map[string]map[hit]bool, error) {
	grants := map[string]map[hit]bool{}
	for number, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 7 {
			return nil, fmt.Errorf("exception line %d: %d columns, want 7", number+1, len(cols))
		}
		if grants[cols[0]] == nil {
			grants[cols[0]] = map[hit]bool{}
		}
		grants[cols[0]][hit{importer: cols[1], imported: cols[2], scope: cols[3]}] = true
	}
	return grants, nil
}
