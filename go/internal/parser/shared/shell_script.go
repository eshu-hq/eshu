// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"path/filepath"
	"regexp"
	"strings"
)

var envAssignPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// ShellLine is one sanitized, simple shell command tied to its 1-based line.
type ShellLine struct {
	Text string
	Line int
}

// ShellWord is one whitespace-delimited shell word with outer quotes removed.
type ShellWord struct {
	Text   string
	Quoted bool
}

type shellHeredoc struct {
	delim     string
	stripTabs bool
}

// SanitizeShellScript preprocesses a shell script (joining backslash-newline
// continuations, skipping heredoc bodies, stripping comments/templates/redirects,
// and recursively sanitizing `sh -c`/`bash -c` inner commands) into simple commands.
func SanitizeShellScript(script string, startLine int) []ShellLine {
	return sanitizeShellScript(script, startLine, 0)
}

func sanitizeShellScript(script string, startLine, depth int) []ShellLine {
	if depth > 8 {
		return nil
	}
	if startLine < 1 {
		startLine = 1
	}
	normalized := strings.ReplaceAll(script, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var (
		out             []ShellLine
		pendingHeredocs []shellHeredoc
	)
	for idx := 0; idx < len(lines); idx++ {
		if len(pendingHeredocs) > 0 {
			cand := lines[idx]
			if pendingHeredocs[0].stripTabs {
				cand = strings.TrimLeft(cand, "\t")
			}
			if cand == pendingHeredocs[0].delim {
				pendingHeredocs = pendingHeredocs[1:]
			}
			continue
		}

		lineNum := startLine + idx
		logicalLine := lines[idx]
		for hasLineContinuation(logicalLine) && idx+1 < len(lines) {
			idx++
			logicalLine = strings.TrimSuffix(logicalLine, "\\") + lines[idx]
		}
		if endIdx, joined, ok := joinMultilineShellDashC(lines, idx, logicalLine); ok {
			logicalLine = joined
			idx = endIdx
		}

		pendingHeredocs = append(pendingHeredocs, scanHeredocs(logicalLine)...)
		cleaned := StripShellRedirects(StripTemplateExpressions(StripShellComment(logicalLine)))
		for _, cmd := range splitShellCommands(cleaned) {
			words := SplitShellCommandWords(cmd)
			if len(words) == 0 {
				continue
			}
			if inner, ok := extractShellDashCCommand(words); ok {
				out = append(out, sanitizeShellScript(inner, lineNum, depth+1)...)
				continue
			}
			out = append(out, ShellLine{Text: cmd, Line: lineNum})
		}
	}
	return out
}

func hasLineContinuation(line string) bool {
	stripped := StripShellComment(line)
	if len(stripped) != len(line) || len(stripped) == 0 {
		return false
	}
	count := 0
	for i := len(stripped) - 1; i >= 0 && stripped[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func joinMultilineShellDashC(lines []string, idx int, first string) (int, string, bool) {
	var q shellQuoteScanner
	for i := 0; i < len(first); {
		if q.quote == 0 && !q.escaped && first[i] == '#' && (i == 0 || isCommentBoundary(first[i-1])) {
			return 0, "", false
		}
		_, i = q.step(first, i)
	}
	if q.quote == 0 || idx+1 >= len(lines) || !hasShellDashCPrefix(first) {
		return 0, "", false
	}
	var b strings.Builder
	b.WriteString(first)
	for j := idx + 1; j < len(lines); j++ {
		b.WriteByte('\n')
		b.WriteString(lines[j])
		for i := 0; i < len(lines[j]); {
			_, i = q.step(lines[j], i)
		}
		if q.quote == 0 {
			return j, b.String(), true
		}
	}
	return 0, "", false
}

func hasShellDashCPrefix(line string) bool {
	cmds := splitShellCommands(line)
	if len(cmds) == 0 {
		return false
	}
	words := SplitShellCommandWords(cmds[len(cmds)-1])
	_, ok := findShellDashCIndex(words)
	return ok
}

func scanHeredocs(line string) []shellHeredoc {
	var out []shellHeredoc
	var q shellQuoteScanner
	for i := 0; i < len(line); {
		if q.quote == 0 && !q.escaped {
			if strings.HasPrefix(line[i:], "{#") {
				if end := strings.Index(line[i+2:], "#}"); end >= 0 {
					i += 2 + end + 2
					continue
				}
				break
			}
			if line[i] == '#' && (i == 0 || isCommentBoundary(line[i-1])) {
				break
			}
			if strings.HasPrefix(line[i:], "<<") {
				if i+2 < len(line) && line[i+2] == '<' {
					for i < len(line) && line[i] == '<' {
						i++
					}
					continue
				}
				j := i + 2
				stripTabs := false
				if j < len(line) && line[j] == '-' {
					stripTabs = true
					j++
				}
				for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
					j++
				}
				delim, end := readHeredocDelim(line, j)
				if delim != "" {
					out = append(out, shellHeredoc{delim: delim, stripTabs: stripTabs})
				}
				i = end
				continue
			}
		}
		_, i = q.step(line, i)
	}
	return out
}

func readHeredocDelim(line string, start int) (string, int) {
	var b strings.Builder
	var q shellQuoteScanner
	i := start
	for i < len(line) {
		prevQuote, prevEsc := q.quote, q.escaped
		if prevQuote == 0 && !prevEsc && (isShellSepOrSpace(line[i]) || line[i] == '#') {
			break
		}
		_, next := q.step(line, i)
		switch {
		case prevEsc:
			b.WriteByte(line[i])
		case q.quote != prevQuote || q.escaped:
			// Quote delimiter or backslash escape marker: do not copy into delimiter name.
		default:
			b.WriteByte(line[i])
		}
		i = next
	}
	return b.String(), i
}

func splitShellCommands(line string) []string {
	var out []string
	var q shellQuoteScanner
	start := 0
	for i := 0; i < len(line); {
		if q.quote == 0 && !q.escaped {
			sepLen := 0
			switch line[i] {
			case ';', '\n', '(', ')':
				sepLen = 1
			case '&', '|':
				sepLen = 1
				if i+1 < len(line) && line[i+1] == line[i] {
					sepLen = 2
				}
			}
			if sepLen > 0 {
				if part := strings.TrimSpace(line[start:i]); part != "" {
					out = append(out, part)
				}
				i += sepLen
				start = i
				continue
			}
		}
		_, i = q.step(line, i)
	}
	if part := strings.TrimSpace(line[start:]); part != "" {
		out = append(out, part)
	}
	return out
}

// SplitShellCommandWords tokenizes one simple shell command respecting quotes.
func SplitShellCommandWords(cmd string) []ShellWord {
	var words []ShellWord
	i := 0
	for i < len(cmd) {
		for i < len(cmd) && (cmd[i] == ' ' || cmd[i] == '\t') {
			i++
		}
		if i >= len(cmd) {
			break
		}
		var b strings.Builder
		quoted := false
		for i < len(cmd) {
			ch := cmd[i]
			if ch == ' ' || ch == '\t' {
				break
			}
			switch {
			case ch == '\'':
				quoted = true
				i++
				for i < len(cmd) && cmd[i] != '\'' {
					b.WriteByte(cmd[i])
					i++
				}
				if i < len(cmd) {
					i++
				}
			case ch == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
				quoted = true
				i += 2
				for i < len(cmd) {
					if cmd[i] == '\\' && i+1 < len(cmd) {
						b.WriteByte(cmd[i+1])
						i += 2
						continue
					}
					if cmd[i] == '\'' {
						i++
						break
					}
					b.WriteByte(cmd[i])
					i++
				}
			case ch == '"':
				quoted = true
				i++
				for i < len(cmd) {
					if cmd[i] == '\\' && i+1 < len(cmd) {
						next := cmd[i+1]
						if next == '"' || next == '\\' || next == '$' || next == '`' {
							b.WriteByte(next)
							i += 2
							continue
						}
						if next == '\n' {
							i += 2
							continue
						}
						b.WriteByte('\\')
						b.WriteByte(next)
						i += 2
						continue
					}
					if cmd[i] == '"' {
						i++
						break
					}
					b.WriteByte(cmd[i])
					i++
				}
			case ch == '\\' && i+1 < len(cmd):
				b.WriteByte(cmd[i+1])
				i += 2
			default:
				b.WriteByte(ch)
				i++
			}
		}
		words = append(words, ShellWord{Text: b.String(), Quoted: quoted})
	}
	return words
}

func skipCommandPrefixes(words []ShellWord) int {
	i := 0
	for i < len(words) {
		w := words[i]
		if w.Quoted {
			break
		}
		if envAssignPattern.MatchString(w.Text) || w.Text == "{{}}" {
			i++
			continue
		}
		base := strings.ToLower(filepath.Base(w.Text))
		switch base {
		case "if", "then", "elif", "else", "do", "while", "until", "time", "!", "command", "exec", "nohup":
			i++
		case "env":
			i++
			for i < len(words) && !words[i].Quoted {
				if envAssignPattern.MatchString(words[i].Text) || strings.HasPrefix(words[i].Text, "-") {
					flag := words[i].Text
					i++
					if (flag == "-u" || flag == "-C") && i < len(words) {
						i++
					}
					continue
				}
				break
			}
		case "sudo":
			i++
			for i < len(words) && !words[i].Quoted && strings.HasPrefix(words[i].Text, "-") {
				flag := words[i].Text
				i++
				if (flag == "-u" || flag == "-g" || flag == "-C" || flag == "-h" || flag == "-p" || flag == "-r" || flag == "-t" || flag == "-U") && i < len(words) {
					i++
				}
			}
		case "nice", "timeout", "chroot":
			i++
			for i < len(words) && !words[i].Quoted && strings.HasPrefix(words[i].Text, "-") {
				i++
			}
			if (base == "timeout" || base == "chroot") && i < len(words) {
				i++
			}
		default:
			return i
		}
	}
	return i
}

func findShellDashCIndex(words []ShellWord) (int, bool) {
	i := skipCommandPrefixes(words)
	if i >= len(words) || words[i].Quoted {
		return 0, false
	}
	cmd := strings.ToLower(filepath.Base(words[i].Text))
	if cmd == "eval" {
		return i, true
	}
	if cmd != "sh" && cmd != "bash" && cmd != "ash" && cmd != "dash" && cmd != "zsh" && cmd != "su" {
		return 0, false
	}
	for j := i + 1; j < len(words); j++ {
		w := words[j]
		if w.Quoted {
			return 0, false
		}
		if w.Text == "--" {
			return 0, false
		}
		if !strings.HasPrefix(w.Text, "-") {
			if cmd == "su" {
				continue
			}
			return 0, false
		}
		if w.Text == "-o" || w.Text == "+o" {
			j++
			continue
		}
		if !strings.HasPrefix(w.Text, "--") && strings.ContainsRune(w.Text[1:], 'c') {
			return j, true
		}
	}
	return 0, false
}

func extractShellDashCCommand(words []ShellWord) (string, bool) {
	idx, ok := findShellDashCIndex(words)
	if !ok || idx+1 >= len(words) {
		return "", false
	}
	arg := words[idx+1]
	if !arg.Quoted {
		return "", false
	}
	return arg.Text, true
}

// ParseShellInstallCommand extracts the package manager verb and package args
// from one sanitized simple shell command.
func ParseShellInstallCommand(cmd string) (tool string, args []string, ok bool) {
	words := SplitShellCommandWords(cmd)
	i := skipCommandPrefixes(words)
	if i >= len(words) || words[i].Quoted {
		return "", nil, false
	}
	lowerTool := strings.ToLower(words[i].Text)
	switch lowerTool {
	case "yum", "dnf", "apt-get", "apt", "apk":
	default:
		return "", nil, false
	}
	actionIdx := -1
	for j := i + 1; j < len(words); j++ {
		w := words[j]
		if !w.Quoted {
			lower := strings.ToLower(w.Text)
			if lower == "install" || lower == "add" {
				actionIdx = j
				break
			}
		}
		if strings.HasPrefix(w.Text, "-") {
			if w.Text == "-o" || w.Text == "-t" || w.Text == "-c" {
				j++
			}
			continue
		}
		return "", nil, false
	}
	if actionIdx < 0 {
		return "", nil, false
	}
	for _, w := range words[actionIdx+1:] {
		if w.Text == "" || w.Text == `\` || strings.HasPrefix(w.Text, "-") {
			continue
		}
		args = append(args, w.Text)
	}
	return lowerTool, args, true
}
