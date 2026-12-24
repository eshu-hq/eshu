// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"fmt"
	"sort"
	"strings"
)

// RenderMarkdown renders the whole registry as one reference document. It backs
// `eshu config validate --reference`. The committed reference under
// docs/public/reference is split into capped pages by RenderPages instead,
// because one document no longer fits the Markdown line cap. The output is
// deterministic (entries sorted by subsystem then name) and ends with exactly
// one newline.
func (r *Registry) RenderMarkdown() string {
	var b strings.Builder
	b.WriteString("# Environment Variable Reference\n\n")
	b.WriteString("<!-- Generated from go/internal/envregistry. Do not edit by hand; ")
	b.WriteString("regenerate with `bash scripts/generate-env-registry-doc.sh`. -->\n\n")
	b.WriteString("This reference is generated from the code-owned registry in ")
	b.WriteString("`go/internal/envregistry`. It covers the core platform subsystems. ")
	b.WriteString("Run `eshu config validate` to check the current environment against it.\n\n")

	bySubsystem := map[string][]Entry{}
	for _, e := range r.Entries() {
		bySubsystem[e.Subsystem] = append(bySubsystem[e.Subsystem], e)
	}
	subsystems := make([]string, 0, len(bySubsystem))
	for s := range bySubsystem {
		subsystems = append(subsystems, s)
	}
	sort.Strings(subsystems)

	for _, subsystem := range subsystems {
		writeSubsystemSection(&b, subsystem, bySubsystem[subsystem])
	}
	// The single trailing newline is load-bearing: CI's whitespace gate
	// (git show --check) rejects a blank line at EOF in the committed doc.
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// writeSubsystemSection writes one "## subsystem" heading and its variable
// table. RenderMarkdown (the single-document CLI view) and the committed
// per-page reference both use it, so a row renders identically in each.
func writeSubsystemSection(b *strings.Builder, subsystem string, entries []Entry) {
	fmt.Fprintf(b, "## %s\n\n", subsystem)
	b.WriteString("| Variable | Type | Default | Notes |\n")
	b.WriteString("| --- | --- | --- | --- |\n")
	for _, e := range entries {
		fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n",
			e.Name, e.Type, defaultCell(e), notesCell(e))
	}
	b.WriteString("\n")
}

func defaultCell(e Entry) string {
	if e.Default == "" {
		return "—"
	}
	return "`" + e.Default + "`"
}

func notesCell(e Entry) string {
	parts := []string{publicText(e.Description)}
	if e.Type == VarEnum && len(e.Allowed) > 0 {
		parts = append(parts, "Allowed: "+strings.Join(backtickEach(e.Allowed), ", ")+".")
	}
	if len(e.Aliases) > 0 {
		parts = append(parts, "Aliases: "+strings.Join(backtickEach(e.Aliases), ", ")+".")
	}
	if e.Deprecated {
		replacement := e.ReplacedBy
		if replacement == "" {
			replacement = "(see description)"
		} else {
			replacement = "`" + replacement + "`"
		}
		parts = append(parts, "Deprecated; use "+replacement+".")
	}
	return strings.Join(parts, " ")
}

func backtickEach(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = "`" + v + "`"
	}
	return out
}
