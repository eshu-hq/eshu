// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func validateSupportMaturityMatrix(repoRoot string, stderr io.Writer) bool {
	fullPath := filepath.Join(repoRoot, supportMaturityRel())
	raw, err := os.ReadFile(fullPath) // #nosec G304 -- repo-confined fixed doc path
	if err != nil {
		return true
	}
	ok := true
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "| Parser ") || strings.HasPrefix(line, "| ---") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 10 {
			continue
		}
		parserName := trimCell(cols[1])
		framework := lowerCell(cols[5])
		query := trimCell(cols[7])
		e2e := trimCell(cols[9])
		if framework == "unsupported" {
			if !isBlankCell(query) || !isBlankCell(e2e) {
				_, _ = fmt.Fprintf(stderr, "%s: unsupported framework/root row for %s cannot claim query surfacing or end-to-end indexing\n", fullPath, parserName)
				ok = false
			}
		}
	}
	return ok
}

func validateLanguagePages(repoRoot string, stderr io.Writer) bool {
	ok := true
	for _, fullPath := range listLanguageMarkdownFiles(repoRoot) {
		raw, err := os.ReadFile(fullPath) // #nosec G304 -- walked under repo docs/public/languages
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: read %s: %v\n", fullPath, err)
			ok = false
			continue
		}
		text := string(raw)
		if strings.Contains(text, fullCapabilityHeader) {
			if !validateFullCapabilityTable(fullPath, text, stderr) {
				ok = false
			}
		} else if strings.Contains(text, compactCapabilityHeader) {
			if !validateCompactCapabilityTable(fullPath, text, stderr) {
				ok = false
			}
		}
	}
	return ok
}

func validateFullCapabilityTable(fullPath, text string, stderr io.Writer) bool {
	ok := true
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "| Capability ") || strings.HasPrefix(line, "| ---") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 9 {
			continue
		}
		capability := trimCell(cols[1])
		status := lowerCell(cols[3])
		graph := trimCell(cols[6])
		unit := trimCell(cols[7])
		integration := trimCell(cols[8])
		switch status {
		case "supported", "partial", "derived":
			if isBlankCell(unit) || isBlankCell(integration) {
				_, _ = fmt.Fprintf(stderr, "%s: %s is %s but lacks unit or integration proof\n", fullPath, capability, status)
				ok = false
			}
			if status == "supported" && isBlankCell(graph) {
				_, _ = fmt.Fprintf(stderr, "%s: %s is supported but lacks a graph/query surface\n", fullPath, capability)
				ok = false
			}
		case "unsupported":
			if !isBlankCell(graph) || !isBlankCell(unit) || !isBlankCell(integration) {
				_, _ = fmt.Fprintf(stderr, "%s: %s is unsupported but carries graph or proof claims\n", fullPath, capability)
				ok = false
			}
		}
	}
	return ok
}

func validateCompactCapabilityTable(fullPath, text string, stderr io.Writer) bool {
	ok := true
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "| Capability ") || strings.HasPrefix(line, "| ---") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 5 {
			continue
		}
		capability := trimCell(cols[1])
		status := lowerCell(cols[3])
		evidence := trimCell(cols[4])
		switch status {
		case "supported", "partial", "derived":
			if isBlankCell(evidence) {
				_, _ = fmt.Fprintf(stderr, "%s: %s is %s but lacks evidence\n", fullPath, capability, status)
				ok = false
			}
		case "unsupported":
			if !isBlankCell(evidence) {
				_, _ = fmt.Fprintf(stderr, "%s: %s is unsupported but carries evidence claims\n", fullPath, capability)
				ok = false
			}
		}
	}
	return ok
}
