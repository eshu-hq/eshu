// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package annotation

import "strings"

// spelledWords maps a tool-name word to its title spelling when plain
// capitalization would be wrong.
var spelledWords = map[string]string{
	"api":       "API",
	"aws":       "AWS",
	"cfg":       "CFG",
	"ci":        "CI",
	"cve":       "CVE",
	"dns":       "DNS",
	"iac":       "IaC",
	"iam":       "IAM",
	"mcp":       "MCP",
	"oncall":    "On-Call",
	"pagerduty": "PagerDuty",
	"pdg":       "PDG",
	"php":       "PHP",
	"sbom":      "SBOM",
	"sql":       "SQL",
	"ssm":       "SSM",
}

// Title returns the human-readable title of a snake_case tool name, for
// example "list_ci_cd_runs" becomes "List CI/CD Runs".
func Title(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return r == '_' })
	out := make([]string, 0, len(words))
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "ci" && i+1 < len(words) && words[i+1] == "cd" {
			out = append(out, "CI/CD")
			i++
			continue
		}
		if spelled, ok := spelledWords[word]; ok {
			out = append(out, spelled)
			continue
		}
		out = append(out, strings.ToUpper(word[:1])+word[1:])
	}
	return strings.Join(out, " ")
}
