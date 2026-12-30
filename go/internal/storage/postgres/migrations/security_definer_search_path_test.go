// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

const hardenSearchPathFile = "007_harden_security_definer_search_path.sql"

var (
	// fromCurrentRe matches the squashed 001 lines that capture the session
	// search_path into a function: ALTER FUNCTION name(args) SET search_path
	// FROM CURRENT;
	fromCurrentRe = regexp.MustCompile(`(?m)^ALTER FUNCTION ([a-z0-9_]+)\(([^)]*)\) SET search_path FROM CURRENT;$`)
	// hardenEntryRe matches one quoted signature in 007's ARRAY list.
	hardenEntryRe = regexp.MustCompile(`'([a-z0-9_]+\([a-z, ]*\))'`)
)

// fromCurrentSignatures returns the type-only regprocedure spelling of every
// function sql pins with SET search_path FROM CURRENT, sorted.
func fromCurrentSignatures(sql string) []string {
	var out []string
	for _, m := range fromCurrentRe.FindAllStringSubmatch(sql, -1) {
		var types []string
		for _, param := range strings.Split(m[2], ",") {
			fields := strings.Fields(param)
			if len(fields) == 0 {
				continue
			}
			// "p_scope_id text" -> "text"; a bare type stays as written.
			types = append(types, fields[len(fields)-1])
		}
		out = append(out, m[1]+"("+strings.Join(types, ", ")+")")
	}
	slices.Sort(out)
	return out
}

// TestHardenSearchPathCoversEveryFromCurrentFunction keeps 007 in lockstep
// with 001: every function whose 001 search_path is captured FROM CURRENT
// (the squash dropped the pre-squash set_config pinning, #13647) must be
// re-pinned by 007, and 007 must not name a function 001 never pinned. The
// live proof of the resulting proconfig is
// TestSupplyChainImpactWinnersResweepCaptureTriggersBindTheirOwnSchemaLive.
func TestHardenSearchPathCoversEveryFromCurrentFunction(t *testing.T) {
	sqlByFile := map[string]string{}
	for _, def := range BootstrapDefinitions() {
		sqlByFile[def.Path[strings.LastIndex(def.Path, "/")+1:]] = def.SQL
	}
	baseline, ok := sqlByFile["001_baseline.sql"]
	if !ok {
		t.Fatal("001_baseline.sql is not a bootstrap definition")
	}
	harden, ok := sqlByFile[hardenSearchPathFile]
	if !ok {
		t.Fatalf("%s is not a bootstrap definition", hardenSearchPathFile)
	}

	want := fromCurrentSignatures(baseline)
	if len(want) == 0 {
		t.Fatal("001_baseline.sql holds no SET search_path FROM CURRENT lines; the parser no longer matches the baseline")
	}
	if deferred := fromCurrentSignatures(DeferredBaselineSQL()); !slices.Equal(deferred, want) {
		t.Fatalf("deferred baseline FROM CURRENT set = %v, want the full baseline's %v", deferred, want)
	}

	var got []string
	for _, m := range hardenEntryRe.FindAllStringSubmatch(harden, -1) {
		got = append(got, m[1])
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("%s re-pins %v, want exactly the 001 FROM CURRENT set %v", hardenSearchPathFile, got, want)
	}

	for _, needle := range []string{
		"SET search_path = pg_catalog, %I, pg_temp",
		"to_regprocedure(format('%I.%s', v_schema, v_signature))",
		"v_schema text := current_schema();",
		"IF v_schema IS NULL THEN",
		"IF v_schema = 'public' THEN",
		"RAISE WARNING",
	} {
		if !strings.Contains(harden, needle) {
			t.Fatalf("%s lost %q: the pin must be pg_catalog first, the applying schema, pg_temp last, and only for functions in current_schema()", hardenSearchPathFile, needle)
		}
	}
}
