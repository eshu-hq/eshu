// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type markdownCommandRecord struct {
	path    string
	line    int
	command string
}

var (
	knownNonRunnableOverlayExampleRE = regexp.MustCompile(
		"^[ \\t]*go[ \\t]+test[ \\t]+\\./internal/reducer[ \\t]+-overlay=<promotion[ \\t]+rule[ \\t]+replaced[ \\t]+with[ \\t]+`return[ \\t]+true`>[ \\t]*\\\\[\\s]+-run[ \\t]+'Branch3\\|RegardlessOfEnvironmentEvidence\\|ContradictingDigest'[ \\t]*$",
	)
	shellPromptLineRE = regexp.MustCompile(`(?m)^\$[ \t]+`)
	runFlagSignalRE   = regexp.MustCompile(`(^|[^A-Za-z0-9_-])--?(?:test\.)?run(?:=|\s)`)
	goflagsSignalRE   = regexp.MustCompile(`GOFLAGS(?:\+?=|\s)`)
	fenceOpenRE       = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

func hasDocumentedTestSignal(s string) bool {
	return goflagsSignalRE.MatchString(s) || runFlagSignalRE.MatchString(s)
}

func isKnownNonRunnableOverlayExample(cmd string) bool {
	return knownNonRunnableOverlayExampleRE.MatchString(cmd)
}

func stripShellPrompts(s string) string {
	return shellPromptLineRE.ReplaceAllString(s, "")
}

func validateDocumentedParserTestCommands(repoRoot, rustSrcRoot string, stderr io.Writer) bool {
	rustDir := filepath.Join(rustSrcRoot, "go", "internal", "parser", "rust")
	if _, statErr := os.Stat(rustDir); os.IsNotExist(statErr) {
		// go/internal/parser retired to eshu-parser in #13355; no in-tree
		// relocated Rust test inventory exists to validate.
		return true
	}
	matcher, err := newRustSelectorMatcher(rustSrcRoot, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: could not derive relocated Rust test inventory: %v\n", err)
		return false
	}

	eval := newCommandEvaluator(matcher)
	mdFiles, err := collectScannedMarkdownFiles(repoRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: documented Rust command scan failed: %v\n", err)
		return false
	}

	var stale []string
	for _, mdPath := range mdFiles {
		raw, readErr := os.ReadFile(mdPath) // #nosec G304 -- repo-confined markdown scan
		if readErr != nil {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: read %s: %v\n", mdPath, readErr)
			return false
		}
		records := extractMarkdownCommandRecords(mdPath, string(raw))
		for _, rec := range records {
			if isKnownNonRunnableOverlayExample(rec.command) {
				continue
			}
			var st evalState
			if eval.commandListIsStale(rec.command, &st) {
				stale = append(stale, fmt.Sprintf("%s:%d:%s", rec.path, rec.line, rec.command))
			}
		}
	}

	if len(stale) == 0 {
		return true
	}
	for _, entry := range stale {
		_, _ = fmt.Fprintln(stderr, entry)
	}
	_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: relocated Rust test commands must target ./internal/parser/rust")
	return false
}

func collectScannedMarkdownFiles(repoRoot string) ([]string, error) {
	seen := make(map[string]struct{})
	var files []string
	add := func(p string) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			files = append(files, p)
		}
	}

	for _, dir := range []string{
		filepath.Join(repoRoot, "docs"),
		filepath.Join(repoRoot, "go", "internal", "parser"),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			continue
		}
		if walkErr := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(p, ".md") {
				add(p)
			}
			return nil
		}); walkErr != nil {
			return nil, walkErr
		}
	}

	rootMatches, err := filepath.Glob(filepath.Join(repoRoot, "*.md"))
	if err != nil {
		return nil, err
	}
	for _, p := range rootMatches {
		info, statErr := os.Stat(p)
		if statErr == nil && !info.IsDir() {
			add(p)
		}
	}

	sort.Strings(files)
	return files, nil
}

// extractMarkdownCommandRecords extracts candidate shell commands from a
// Markdown document: fenced code blocks, inline code spans (single or multi
// backtick), logical backslash-continuation blocks, and bare single/multi-line
// shell commands outside fenced blocks.
func extractMarkdownCommandRecords(filePath, content string) []markdownCommandRecord {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")

	var records []markdownCommandRecord
	var outsideLines []string
	var outsideLineNums []int

	flushOutside := func() {
		if len(outsideLines) == 0 {
			return
		}
		records = append(records, extractOutsideFenceRecords(filePath, outsideLines, outsideLineNums)...)
		outsideLines = nil
		outsideLineNums = nil
	}

	i := 0
	for i < len(lines) {
		if fenceChar, fenceLen, ok := parseFenceOpen(lines[i]); ok {
			flushOutside()
			startLine := i + 1
			i++
			var body []string
			for i < len(lines) {
				if isFenceClose(lines[i], fenceChar, fenceLen) {
					i++
					break
				}
				body = append(body, lines[i])
				i++
			}
			block := strings.Join(body, "\n")
			if stripped, heredocOK := stripShellHeredocBodies(block); heredocOK {
				if !hasDocumentedTestSignal(stripped) {
					continue
				}
				block = stripped
			} else if !hasDocumentedTestSignal(block) {
				continue
			}
			cmd := strings.TrimRight(stripShellPrompts(block), "\n")
			if cmd != "" {
				records = append(records, markdownCommandRecord{
					path:    filePath,
					line:    startLine,
					command: cmd,
				})
			}
			continue
		}
		outsideLines = append(outsideLines, lines[i])
		outsideLineNums = append(outsideLineNums, i+1)
		i++
	}
	flushOutside()
	return records
}

func parseFenceOpen(line string) (fenceChar byte, fenceLen int, ok bool) {
	m := fenceOpenRE.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	fence := m[1]
	info := m[2]
	if fence[0] == '`' && strings.Contains(info, "`") {
		// CommonMark: backtick fence info strings cannot contain backticks,
		// so a line like ```cmd``` is an inline code span, not a code fence.
		return 0, 0, false
	}
	return fence[0], len(fence), true
}

func isFenceClose(line string, fenceChar byte, minLen int) bool {
	trimmed := line
	spaces := 0
	for spaces < len(trimmed) && spaces < 3 && trimmed[spaces] == ' ' {
		spaces++
	}
	trimmed = trimmed[spaces:]
	count := 0
	for count < len(trimmed) && trimmed[count] == fenceChar {
		count++
	}
	if count < minLen {
		return false
	}
	rest := trimmed[count:]
	return strings.Trim(rest, " \t\r") == ""
}

func extractOutsideFenceRecords(filePath string, lines []string, lineNums []int) []markdownCommandRecord {
	var records []markdownCommandRecord

	// 1. Scan for inline code spans (`...`, ``...``, ```...```).
	// Single-backtick spans may span multiple lines; multi-backtick spans match
	// on the same line (matching the original scanner's inline_code_candidate).
	joined := strings.Join(lines, "\n")
	lineStartOffsets := make([]int, len(lines))
	offset := 0
	for idx, l := range lines {
		lineStartOffsets[idx] = offset
		offset += len(l) + 1
	}
	lineIdxAt := func(pos int) int {
		lo, hi := 0, len(lineStartOffsets)-1
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if lineStartOffsets[mid] <= pos {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		return lo
	}

	inMultilineCodeSpan := make([]bool, len(lines))

	for pos := 0; pos < len(joined); {
		if joined[pos] != '`' {
			pos++
			continue
		}
		tickStart := pos
		for pos < len(joined) && joined[pos] == '`' {
			pos++
		}
		tickLen := pos - tickStart
		closeIdx := findClosingTicks(joined, pos, tickLen)
		if closeIdx < 0 {
			continue
		}
		span := joined[pos:closeIdx]
		startIdx := lineIdxAt(tickStart)
		endIdx := lineIdxAt(closeIdx + tickLen - 1)
		spanLine := lineNums[startIdx]
		pos = closeIdx + tickLen

		if tickLen > 1 && strings.Contains(span, "\n") {
			continue
		}
		if startIdx < endIdx {
			for k := startIdx; k <= endIdx; k++ {
				inMultilineCodeSpan[k] = true
			}
		}
		if !hasDocumentedTestSignal(span) {
			continue
		}
		cmd := strings.TrimRight(stripShellPrompts(span), "\n")
		if cmd != "" {
			records = append(records, markdownCommandRecord{
				path:    filePath,
				line:    spanLine,
				command: cmd,
			})
		}
	}

	// 2. Scan raw lines (backslash continuations, bare lines without backticks,
	// and multiline stateful preambles without backticks).
	for i := 0; i < len(lines); {
		if inMultilineCodeSpan[i] {
			i++
			continue
		}
		line := lines[i]
		// Backslash continuation block (even if a line contains backticks,
		// e.g. NOTE='...`return true`...' bash -lc \ ...).
		if endsWithBackslashContinuation(line) {
			startLine := lineNums[i]
			var parts []string
			parts = append(parts, line)
			i++
			for i < len(lines) {
				parts = append(parts, lines[i])
				cont := endsWithBackslashContinuation(lines[i])
				i++
				if !cont {
					break
				}
			}
			cmd := strings.TrimRight(stripShellPrompts(strings.Join(parts, "\n")), "\n")
			if hasDocumentedTestSignal(cmd) {
				records = append(records, markdownCommandRecord{
					path:    filePath,
					line:    startLine,
					command: cmd,
				})
			}
			continue
		}

		// Single raw line without backticks.
		if !strings.Contains(line, "`") {
			cmd := strings.TrimRight(stripShellPrompts(line), "\n")
			if hasDocumentedTestSignal(cmd) {
				records = append(records, markdownCommandRecord{
					path:    filePath,
					line:    lineNums[i],
					command: cmd,
				})
			}
			// Check for a multiline stateful preamble starting on this line
			// (cd / export / GOFLAGS assignment followed by subsequent command lines
			// without backticks; export/GOFLAGS blocks bridge blank and # comment lines).
			trimmed := strings.TrimSpace(cmd)
			if startsMultilineRawPreamble(trimmed) && i+1 < len(lines) {
				startLine := lineNums[i]
				block := collectMultilineRawPreambleBlock(lines, i, startsExportOrGoflagsPreamble(trimmed))
				if len(block) > 1 {
					joinedBlock := strings.TrimRight(stripShellPrompts(strings.Join(block, "\n")), "\n")
					if hasDocumentedTestSignal(joinedBlock) {
						records = append(records, markdownCommandRecord{
							path:    filePath,
							line:    startLine,
							command: joinedBlock,
						})
					}
				}
			}
		}
		i++
	}

	return records
}

func findClosingTicks(s string, start, tickLen int) int {
	for i := start; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		runStart := i
		for i < len(s) && s[i] == '`' {
			i++
		}
		if i-runStart == tickLen {
			return runStart
		}
	}
	return -1
}

func endsWithBackslashContinuation(line string) bool {
	trimmed := strings.TrimRight(line, " \t")
	return strings.HasSuffix(trimmed, `\`)
}

func startsMultilineRawPreamble(trimmed string) bool {
	if strings.HasPrefix(trimmed, "cd ") || strings.HasPrefix(trimmed, "cd\t") {
		return true
	}
	return startsExportOrGoflagsPreamble(trimmed)
}

func startsExportOrGoflagsPreamble(trimmed string) bool {
	if strings.HasPrefix(trimmed, "export ") ||
		strings.HasPrefix(trimmed, "export\t") ||
		strings.HasPrefix(trimmed, "GOFLAGS=") ||
		strings.HasPrefix(trimmed, "GOFLAGS+=") {
		return true
	}
	first := trimmed
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		first = trimmed[:idx]
	}
	return isShellAssignment(first) &&
		(strings.Contains(trimmed, "GOFLAGS=") || strings.Contains(trimmed, "GOFLAGS+="))
}

func isRawShellPreambleLine(trimmed string) bool {
	if _, hasOp := firstShellOperator(trimmed); hasOp {
		return false
	}
	toks, valid := tokenizeShellCommand(trimmed)
	if !valid || len(toks) == 0 {
		return false
	}
	switch toks[0].text {
	case "export", "unset", "cd", "true", "false":
		return true
	}
	for _, tok := range toks {
		if !isShellAssignment(tok.text) {
			return false
		}
	}
	return true
}

func collectMultilineRawPreambleBlock(lines []string, start int, allowBlankAndComment bool) []string {
	block := []string{lines[start]}
	if !allowBlankAndComment {
		for j := start + 1; j < len(lines) && strings.TrimSpace(lines[j]) != "" && !strings.Contains(lines[j], "`"); j++ {
			block = append(block, lines[j])
		}
		return block
	}

	for j := start + 1; j < len(lines) && !strings.Contains(lines[j], "`"); j++ {
		nextLine := lines[j]
		nextTrimmed := strings.TrimSpace(stripShellPrompts(nextLine))
		if nextTrimmed == "" || strings.HasPrefix(nextTrimmed, "#") {
			block = append(block, nextLine)
			continue
		}
		block = append(block, nextLine)
		for endsWithBackslashContinuation(nextLine) && j+1 < len(lines) && !strings.Contains(lines[j+1], "`") {
			j++
			nextLine = lines[j]
			block = append(block, nextLine)
		}
		if !isRawShellPreambleLine(nextTrimmed) {
			break
		}
	}

	for len(block) > 1 {
		last := strings.TrimSpace(stripShellPrompts(block[len(block)-1]))
		if last == "" || strings.HasPrefix(last, "#") {
			block = block[:len(block)-1]
		} else {
			break
		}
	}
	return block
}
