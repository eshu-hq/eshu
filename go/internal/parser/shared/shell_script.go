// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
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
	normalized := stripJinjaSpans(strings.ReplaceAll(script, "\r\n", "\n"))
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
		for {
			progressed := false
			for hasLineContinuation(logicalLine) && idx+1 < len(lines) {
				idx++
				logicalLine = strings.TrimSuffix(logicalLine, "\\") + lines[idx]
				progressed = true
			}
			if endIdx, joined, ok := joinMultilineQuotedOrSubshell(lines, idx, logicalLine); ok {
				logicalLine = joined
				idx = endIdx
				progressed = true
			}
			if !progressed {
				break
			}
		}

		pendingHeredocs = append(pendingHeredocs, scanHeredocs(logicalLine)...)
		cleaned := StripShellRedirects(StripTemplateExpressions(StripShellComment(logicalLine)))
		for _, cmd := range splitShellCommands(cleaned) {
			words := SplitShellCommandWords(cmd)
			if len(words) == 0 {
				continue
			}
			if idx, ok := findShellDashCIndex(words); ok && idx+1 < len(words) && words[idx+1].Quoted {
				out = append(out, sanitizeShellScript(words[idx+1].Text, lineNum, depth+1)...)
				continue
			}
			out = append(out, ShellLine{Text: cmd, Line: lineNum})
		}
	}
	return out
}

func hasLineContinuation(line string) bool {
	if len(line) == 0 || line[len(line)-1] != '\\' {
		return false
	}
	var sc shellScanner
	for i := 0; i < len(line); {
		i = sc.step(line, i)
	}
	return sc.escaped && sc.mode() != modeANSICQuote
}

func joinMultilineQuotedOrSubshell(lines []string, idx int, first string) (int, string, bool) {
	if idx+1 >= len(lines) {
		return 0, "", false
	}
	var sc shellScanner
	for i := 0; i < len(first); {
		i = sc.step(first, i)
	}
	if sc.mode() == modeNormal {
		return 0, "", false
	}
	var b strings.Builder
	b.WriteString(first)
	for j := idx + 1; j < len(lines); j++ {
		_ = sc.step("\n", 0)
		b.WriteByte('\n')
		b.WriteString(lines[j])
		for i := 0; i < len(lines[j]); {
			i = sc.step(lines[j], i)
		}
		if sc.mode() == modeNormal {
			return j, b.String(), true
		}
	}
	return 0, "", false
}

func scanHeredocs(line string) []shellHeredoc {
	var out []shellHeredoc
	var sc shellScanner
	for i := 0; i < len(line); {
		if sc.inTopLevel() {
			if line[i] == '#' && (i == 0 || isShellSepOrSpace(line[i-1])) {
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
				stripTabs := j < len(line) && line[j] == '-'
				if stripTabs {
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
		i = sc.step(line, i)
	}
	return out
}

func readHeredocDelim(line string, start int) (string, int) {
	var b strings.Builder
	var sc shellScanner
	i := start
	for i < len(line) {
		prevMode, prevEsc := sc.mode(), sc.escaped
		if prevMode == modeNormal && !prevEsc && (isShellSepOrSpace(line[i]) || line[i] == '#') {
			break
		}
		next := sc.step(line, i)
		if prevEsc || (sc.mode() == prevMode && !sc.escaped) {
			b.WriteByte(line[i])
		}
		i = next
	}
	return b.String(), i
}

func splitShellCommands(line string) []string {
	var out []string
	var sc shellScanner
	start := 0
	for i := 0; i < len(line); {
		if sc.inTopLevel() {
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
		i = sc.step(line, i)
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
			case ch == '\'', ch == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
				ansi := ch == '$'
				if ansi {
					i++
				}
				quoted = true
				for i++; i < len(cmd) && cmd[i] != '\''; {
					if ansi && cmd[i] == '\\' {
						next, decoded := decodeANSICEscape(cmd, i)
						b.WriteString(decoded)
						i = next
						continue
					}
					b.WriteByte(cmd[i])
					i++
				}
				if i < len(cmd) {
					i++
				}
			case ch == '"':
				quoted = true
				for i++; i < len(cmd) && cmd[i] != '"'; {
					if cmd[i] == '\\' && i+1 < len(cmd) {
						next := cmd[i+1]
						if next == '"' || next == '\\' || next == '$' || next == '`' {
							b.WriteByte(next)
						} else if next != '\n' {
							b.WriteByte('\\')
							b.WriteByte(next)
						}
						i += 2
						continue
					}
					b.WriteByte(cmd[i])
					i++
				}
				if i < len(cmd) {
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

var ansiCEscapeTable = [256]byte{
	'a': '\a', 'b': '\b', 'e': 0x1b, 'E': 0x1b, 'f': '\f',
	'n': '\n', 'r': '\r', 't': '\t', 'v': '\v', '\\': '\\', '\'': '\'', '"': '"', '?': '?',
}

func isRadixDigit(c byte, base int) bool {
	if c >= '0' && c <= '7' {
		return true
	}
	return base == 16 && ((c >= '8' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'))
}

func decodeANSICEscape(s string, i int) (int, string) {
	if i+1 >= len(s) {
		return i + 1, `\`
	}
	ch := s[i+1]
	if b := ansiCEscapeTable[ch]; b != 0 {
		return i + 2, string([]byte{b})
	}
	base, start, maxD := 16, i+2, 0
	switch ch {
	case '0', '1', '2', '3', '4', '5', '6', '7':
		base, start, maxD = 8, i+1, 3
	case 'x':
		maxD = 2
	case 'u':
		maxD = 4
	case 'U':
		maxD = 8
	default:
		return i + 2, s[i : i+2]
	}
	j := start
	for j < len(s) && j-start < maxD && isRadixDigit(s[j], base) {
		j++
	}
	if j == start {
		return i + 2, s[i : i+2]
	}
	if ch == 'u' || ch == 'U' {
		val, err := strconv.ParseUint(s[start:j], base, 32)
		if err != nil || val > unicode.MaxRune {
			return j, string(unicode.ReplacementChar)
		}
		return j, string(rune(val))
	}
	val, err := strconv.ParseUint(s[start:j], base, 16)
	if err != nil {
		return i + 2, s[i : i+2]
	}
	return j, string([]byte{byte(val & 0xff)})
}

func skipCommandPrefixes(words []ShellWord) int {
	i := 0
	for i < len(words) && !words[i].Quoted {
		w := words[i]
		if envAssignPattern.MatchString(w.Text) || w.Text == "{{}}" {
			i++
			continue
		}
		base := strings.ToLower(filepath.Base(w.Text))
		switch base {
		case "if", "then", "elif", "else", "do", "while", "until", "time", "!", "command", "exec", "nohup":
			i++
		case "env":
			for i++; i < len(words) && !words[i].Quoted && (envAssignPattern.MatchString(words[i].Text) || strings.HasPrefix(words[i].Text, "-")); i++ {
				if (words[i].Text == "-u" || words[i].Text == "-C") && i+1 < len(words) {
					i++
				}
			}
		case "sudo":
			for i++; i < len(words) && !words[i].Quoted && strings.HasPrefix(words[i].Text, "-"); i++ {
				if len(words[i].Text) == 2 && strings.ContainsRune("ugChprtU", rune(words[i].Text[1])) && i+1 < len(words) {
					i++
				}
			}
		case "nice", "timeout", "chroot":
			for i++; i < len(words) && !words[i].Quoted && strings.HasPrefix(words[i].Text, "-"); i++ {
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
		if w.Quoted || w.Text == "--" {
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

func isValueInstallOption(tool, flag string) bool {
	name, _, _ := strings.Cut(flag, "=")
	switch tool {
	case "apt", "apt-get":
		return name == "-o" || name == "--option" || name == "-t" || name == "--target-release" ||
			name == "-c" || name == "--config-file" || name == "-a" || name == "--host-architecture"
	case "apk":
		return name == "--virtual" || name == "-t" || name == "--repository" || name == "-X" ||
			name == "--keys-dir" || name == "--root" || name == "--arch" || name == "--wait"
	case "yum", "dnf":
		return name == "--setopt" || name == "--enablerepo" || name == "--disablerepo" || name == "--installroot" ||
			name == "--releasever" || name == "-c" || name == "--config" || name == "--repo" ||
			name == "--repofrompath" || name == "-x" || name == "--exclude" || name == "-R" || name == "--randomwait"
	}
	return false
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
	if lowerTool != "yum" && lowerTool != "dnf" && lowerTool != "apt-get" && lowerTool != "apt" && lowerTool != "apk" {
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
			if isValueInstallOption(lowerTool, w.Text) && !strings.Contains(w.Text, "=") {
				j++
			}
			continue
		}
		return "", nil, false
	}
	if actionIdx < 0 {
		return "", nil, false
	}
	for j := actionIdx + 1; j < len(words); j++ {
		w := words[j]
		if w.Text == "" || w.Text == `\` {
			continue
		}
		if strings.HasPrefix(w.Text, "-") {
			if isValueInstallOption(lowerTool, w.Text) && !strings.Contains(w.Text, "=") {
				j++
			}
			continue
		}
		args = append(args, w.Text)
	}
	return lowerTool, args, true
}
