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
type ban struct{ id, file, subject, target string }

// parseLedger returns the import bans this package enforces and the member
// directories of each structural rule, keyed by rule id.
//
// Rows the compiler or depguard already enforce are checked here too: if the
// import that made a cycle goes away, the ban must not silently lapse.
func parseLedger(text string) ([]ban, map[string][]string, error) {
	var bans []ban
	members := map[string][]string{}
	for number, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != columns {
			return nil, nil, fmt.Errorf("ledger line %d: %d columns, want %d", number+1, len(cols), columns)
		}
		switch cols[colKind] {
		case "member":
			members[cols[colID]] = append(members[cols[colID]], cols[colSubject])
		case "import":
			disposition := cols[colDisposition]
			enforced := disposition == banTest || disposition == "compiler-cycle" ||
				strings.HasPrefix(disposition, "depguard:")
			// A file-scoped depguard rule lists exempt files, which a package
			// pair cannot express.
			if enforced && !strings.HasPrefix(cols[colDetail], fileScoped) {
				bans = append(bans, ban{id: cols[colID], file: cols[colFile], subject: cols[colSubject], target: cols[colTarget]})
			}
		}
	}
	return bans, members, nil
}
