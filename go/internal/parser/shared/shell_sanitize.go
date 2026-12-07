// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"regexp"
	"strings"
)

var (
	validOSPackageNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	pythonInterpPkgPattern    = regexp.MustCompile(`^python(?:2(?:\.\d+)?|3(?:\.\d+)?)?$`)
	rubyInterpPkgPattern      = regexp.MustCompile(`^ruby(?:\d+(?:\.\d+)?)?$`)
	phpInterpPkgPattern       = regexp.MustCompile(`^php(?:\d+(?:\.\d+)?)?(?:-cli)?$`)
	tomcatInterpPkgPattern    = regexp.MustCompile(`^tomcat(\d+)$`)
)

// IsValidOSPackageName reports whether name matches the strict OS package
// identifier grammar without shell operators, quotes, or template punctuation.
func IsValidOSPackageName(name string) bool {
	return validOSPackageNamePattern.MatchString(name)
}

// IsSecretKeyName reports whether key matches a credential-bearing field or
// variable name that must never emit a literal value.
func IsSecretKeyName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	for _, token := range []string{
		"password", "passwd", "secret", "token", "api_key", "apikey",
		"private_key", "access_key", "credential", "auth_key", "passphrase",
		"keystore_pass", "truststore_pass", "vault_pass", "signing_key",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// IsSecretDependencyName reports whether name is a secret key or credential
// token (such as pwd, auth, pass, token, secret) rather than an OS package.
func IsSecretDependencyName(name string) bool {
	if IsSecretKeyName(name) {
		return true
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(strings.TrimSpace(name)), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	}) {
		switch part {
		case "pwd", "auth", "pass", "token", "secret", "password", "passwd", "credential", "apikey":
			return true
		}
	}
	return false
}

// MatchInterpreterPackageRuntime matches exact or versioned OS interpreter
// packages (never library bindings such as python3-pip or ruby-bundler).
func MatchInterpreterPackageRuntime(pkgName, pkgVer string) (runtime, version string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(pkgName))
	if m := tomcatInterpPkgPattern.FindStringSubmatch(lower); len(m) == 2 {
		ver := strings.TrimSpace(pkgVer)
		if ver == "" {
			ver = m[1]
		}
		return "tomcat", ver, ver != ""
	}
	if pkgVer == "" {
		return "", "", false
	}
	switch {
	case lower == "nodejs" || lower == "node":
		return "node", pkgVer, true
	case pythonInterpPkgPattern.MatchString(lower):
		return "python", pkgVer, true
	case lower == "golang" || lower == "go":
		return "go", pkgVer, true
	case rubyInterpPkgPattern.MatchString(lower):
		return "ruby", pkgVer, true
	case phpInterpPkgPattern.MatchString(lower):
		return "php", pkgVer, true
	default:
		return "", "", false
	}
}

type shellScanMode uint8

const (
	modeNormal shellScanMode = iota
	modeSingleQuote
	modeANSICQuote
	modeDoubleQuote
	modeCmdSubst
	modeBacktick
	maxShellCaseDepth = 64
)

type shellCaseFrame struct {
	parenDepth int
	sawIn      bool
	inPattern  bool
}

type shellScanFrame struct {
	mode         shellScanMode
	parenDepth   int
	caseStack    []shellCaseFrame
	atCmdPos     bool
	inWord       bool
	inComment    bool
	failedClosed bool
}

type shellScanner struct {
	stack           []shellScanFrame
	escaped         bool
	disableComments bool
	plainQuotesOnly bool
}

func (sc *shellScanner) mode() shellScanMode {
	if len(sc.stack) == 0 {
		return modeNormal
	}
	return sc.stack[len(sc.stack)-1].mode
}

func (sc *shellScanner) inTopLevel() bool {
	return len(sc.stack) <= 1 && !sc.escaped && (len(sc.stack) == 0 || !sc.stack[0].inComment)
}

func (sc *shellScanner) push(mode shellScanMode) {
	sc.stack = append(sc.stack, shellScanFrame{mode: mode, atCmdPos: mode == modeCmdSubst || mode == modeBacktick})
}

func (sc *shellScanner) pop() {
	if len(sc.stack) > 1 {
		sc.stack = sc.stack[:len(sc.stack)-1]
	}
}

func (sc *shellScanner) step(s string, i int) int {
	if len(sc.stack) == 0 {
		sc.stack = []shellScanFrame{{mode: modeNormal, atCmdPos: true}}
	}
	ch, frame := s[i], &sc.stack[len(sc.stack)-1]
	if sc.escaped {
		sc.escaped = false
		if frame.mode != modeANSICQuote && frame.mode != modeDoubleQuote && ch != '\n' {
			frame.inWord, frame.atCmdPos = true, false
		}
		return i + 1
	}
	switch frame.mode {
	case modeSingleQuote, modeANSICQuote:
		if ch == '\\' && frame.mode == modeANSICQuote {
			sc.escaped = true
		} else if ch == '\'' {
			sc.pop()
		}
		return i + 1
	case modeDoubleQuote:
		switch {
		case ch == '\\':
			sc.escaped = true
		case !sc.plainQuotesOnly && ch == '$' && i+1 < len(s) && s[i+1] == '(':
			sc.push(modeCmdSubst)
			return i + 2
		case !sc.plainQuotesOnly && ch == '`':
			sc.push(modeBacktick)
		case ch == '"':
			sc.pop()
		}
		return i + 1
	case modeNormal, modeCmdSubst, modeBacktick:
	}
	if frame.inComment {
		if ch == '\n' {
			frame.inComment, frame.atCmdPos, frame.inWord = false, true, false
		}
		return i + 1
	}
	switch {
	case !sc.disableComments && ch == '#' && (i == 0 || isShellSepOrSpace(s[i-1])):
		frame.inComment, frame.inWord = true, false
	case ch == '\\':
		sc.escaped = true
	case frame.mode == modeBacktick && ch == '`':
		sc.pop()
	case !sc.plainQuotesOnly && ch == '$' && i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '('):
		frame.inWord, frame.atCmdPos = true, false
		m := modeANSICQuote
		if s[i+1] == '(' {
			m = modeCmdSubst
		}
		sc.push(m)
		return i + 2
	case ch == '\'' || ch == '"':
		frame.inWord, frame.atCmdPos = true, false
		m := modeSingleQuote
		if ch == '"' {
			m = modeDoubleQuote
		}
		sc.push(m)
	case ch == '`' && !sc.plainQuotesOnly:
		frame.inWord, frame.atCmdPos = true, false
		sc.push(modeBacktick)
	case frame.mode == modeCmdSubst:
		return sc.stepCmdSubstToken(s, i)
	}
	return i + 1
}

func isShellIdentByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func (sc *shellScanner) stepCmdSubstToken(s string, i int) int {
	frame := &sc.stack[len(sc.stack)-1]
	if frame.failedClosed {
		return i + 1
	}
	var top *shellCaseFrame
	if n := len(frame.caseStack); n > 0 {
		top = &frame.caseStack[n-1]
	}
	switch s[i] {
	case '(':
		frame.parenDepth, frame.inWord = frame.parenDepth+1, false
		frame.atCmdPos = top == nil || !top.inPattern
		return i + 1
	case ')':
		frame.inWord = false
		if top != nil && top.sawIn && (frame.parenDepth == top.parenDepth || (top.inPattern && frame.parenDepth == top.parenDepth+1)) {
			if frame.parenDepth > top.parenDepth {
				frame.parenDepth--
			}
			top.inPattern, frame.atCmdPos = false, true
		} else if frame.parenDepth > 0 {
			frame.parenDepth, frame.atCmdPos = frame.parenDepth-1, false
		} else {
			sc.pop()
		}
		return i + 1
	case ';':
		if top != nil && top.sawIn && frame.parenDepth == top.parenDepth && i+1 < len(s) && (s[i+1] == ';' || s[i+1] == '&') {
			stepLen := 2
			if s[i+1] == ';' && i+2 < len(s) && s[i+2] == '&' {
				stepLen = 3
			}
			top.inPattern, frame.atCmdPos, frame.inWord = true, false, false
			return i + stepLen
		}
	}
	if isShellSepOrSpace(s[i]) {
		frame.inWord = false
		if s[i] == ';' || s[i] == '&' || s[i] == '\n' || (s[i] == '|' && (top == nil || !top.inPattern)) {
			frame.atCmdPos = true
		}
		return i + 1
	}
	if !frame.inWord {
		if frame.atCmdPos && (s[i] == '{' || s[i] == '!') && (i+1 == len(s) || isShellSepOrSpace(s[i+1])) {
			return i + 1
		}
		wordEnd := i
		for wordEnd < len(s) && isShellIdentByte(s[wordEnd]) {
			wordEnd++
		}
		if wordEnd > i && (wordEnd == len(s) || isShellSepOrSpace(s[wordEnd]) || s[wordEnd] == '#') {
			switch s[i:wordEnd] {
			case "case":
				if frame.atCmdPos {
					if len(frame.caseStack) >= maxShellCaseDepth {
						frame.failedClosed = true
					} else {
						frame.caseStack = append(frame.caseStack, shellCaseFrame{parenDepth: frame.parenDepth})
					}
					frame.atCmdPos = false
					return wordEnd
				}
			case "in":
				if top != nil && !top.sawIn && frame.parenDepth == top.parenDepth {
					top.sawIn, top.inPattern, frame.atCmdPos = true, true, false
					return wordEnd
				}
			case "esac":
				if top != nil && top.sawIn && frame.parenDepth == top.parenDepth && (top.inPattern || frame.atCmdPos) {
					frame.caseStack = frame.caseStack[:len(frame.caseStack)-1]
					frame.atCmdPos = false
					return wordEnd
				}
			case "if", "then", "elif", "else", "do", "while", "until", "time":
				if frame.atCmdPos {
					return wordEnd
				}
			}
		}
		frame.inWord, frame.atCmdPos = true, false
	}
	return i + 1
}

func isShellSepOrSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == ';' || b == '&' || b == '|' || b == '(' || b == ')' || b == '>' || b == '<'
}

// StripShellComment removes an unquoted inline `#` comment from a shell line.
func StripShellComment(line string) string {
	var sc shellScanner
	for i := 0; i < len(line); {
		if sc.inTopLevel() && strings.HasPrefix(line[i:], "{#") {
			if end := strings.Index(line[i+2:], "#}"); end >= 0 {
				i += 2 + end + 2
				continue
			}
			return line
		}
		if sc.inTopLevel() && line[i] == '#' && (i == 0 || isShellSepOrSpace(line[i-1])) {
			return line[:i]
		}
		i = sc.step(line, i)
	}
	return line
}

func writeJinjaSpan(out *strings.Builder, s string, i int) (int, bool) {
	end, repl := len(s), " "
	switch {
	case strings.HasPrefix(s[i:], "{#"):
		if closeIdx := strings.Index(s[i+2:], "#}"); closeIdx >= 0 {
			end = i + 2 + closeIdx + 2
		}
	case strings.HasPrefix(s[i:], "{%"):
		end = findBalancedDelimEnd(s, i+2, "%}")
	case strings.HasPrefix(s[i:], "{{"):
		end, repl = findBalancedDelimEnd(s, i+2, "}}"), "{{}}"
	default:
		return 0, false
	}
	out.WriteString(repl)
	out.WriteString(strings.Repeat("\n", strings.Count(s[i:end], "\n")))
	return end, true
}

func stripJinjaSpans(s string) string {
	if !strings.Contains(s, "{#") && !strings.Contains(s, "{%") && !strings.Contains(s, "{{") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if end, ok := writeJinjaSpan(&out, s, i); ok {
			i = end
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// StripTemplateExpressions replaces `{{ ... }}`, `{# ... #}`, `{% ... %}`,
// `${ ... }`, `$(...)`, and backtick spans with inert markers while skipping
// shell expansions inside single quotes, ANSI-C quotes, and backslash escapes.
func StripTemplateExpressions(line string) string {
	if !strings.Contains(line, "{{") && !strings.Contains(line, "{#") && !strings.Contains(line, "{%") &&
		!strings.Contains(line, "${") && !strings.Contains(line, "$(") && !strings.Contains(line, "`") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line))
	var sc shellScanner
	for i := 0; i < len(line); {
		if end, ok := writeJinjaSpan(&out, line, i); ok {
			i = end
			continue
		}
		inComment := len(sc.stack) > 0 && sc.stack[len(sc.stack)-1].inComment
		if mode := sc.mode(); !sc.escaped && !inComment && mode != modeSingleQuote && mode != modeANSICQuote {
			end := -1
			switch {
			case strings.HasPrefix(line[i:], "${"):
				end = findParamSubstEnd(line, i+2)
			case strings.HasPrefix(line[i:], "$("):
				end = findScanModeEnd(line, i+2, modeCmdSubst)
			case line[i] == '`':
				end = findScanModeEnd(line, i+1, modeBacktick)
			}
			if end >= 0 {
				i = end
				out.WriteString("{{}}")
				continue
			}
		}
		next := sc.step(line, i)
		out.WriteString(line[i:next])
		i = next
	}
	return out.String()
}

func findBalancedDelimEnd(s string, start int, delim string) int {
	sc := shellScanner{disableComments: true, plainQuotesOnly: true}
	for i := start; i < len(s); i = sc.step(s, i) {
		if sc.inTopLevel() && strings.HasPrefix(s[i:], delim) {
			return i + len(delim)
		}
	}
	return len(s)
}

func findParamSubstEnd(s string, start int) int {
	depth, sc := 1, shellScanner{disableComments: true}
	for i := start; i < len(s); {
		if sc.inTopLevel() && (s[i] == '{' || s[i] == '}') {
			if s[i] == '{' {
				depth++
			} else {
				depth--
			}
			if depth == 0 {
				return i + 1
			}
			i++
			continue
		}
		i = sc.step(s, i)
	}
	return len(s)
}

func findScanModeEnd(s string, start int, mode shellScanMode) int {
	sc := shellScanner{stack: []shellScanFrame{{mode: modeNormal}, {mode: mode, atCmdPos: true}}}
	for i := start; i < len(s); {
		if i = sc.step(s, i); len(sc.stack) == 1 {
			return i
		}
	}
	return len(s)
}

// StripShellRedirects removes unquoted shell file-descriptor redirects such as
// `2>&1`, `1>&2`, `2>/dev/null`, `&>/dev/null`, and `<<< word` from a command.
func StripShellRedirects(line string) string {
	var out strings.Builder
	out.Grow(len(line))
	var sc shellScanner
	for i := 0; i < len(line); {
		if sc.inTopLevel() {
			if end, ok := matchShellRedirect(line, i); ok {
				out.WriteByte(' ')
				i = end
				continue
			}
		}
		next := sc.step(line, i)
		out.WriteString(line[i:next])
		i = next
	}
	return out.String()
}

func matchShellRedirect(line string, i int) (int, bool) {
	opStart, ch := i, line[i]
	switch {
	case ch >= '0' && ch <= '9' && (i == 0 || isShellSepOrSpace(line[i-1])):
		for opStart = i + 1; opStart < len(line) && line[opStart] >= '0' && line[opStart] <= '9'; opStart++ {
		}
		if opStart == len(line) || (line[opStart] != '>' && line[opStart] != '<') {
			return 0, false
		}
	case ch == '&' && i+1 < len(line) && line[i+1] == '>':
		opStart = i + 1
	case ch != '>' && ch != '<':
		return 0, false
	}
	j := opStart + 1
	if op := line[opStart:]; strings.HasPrefix(op, "<<<") || strings.HasPrefix(op, "<<-") {
		j += 2
	} else if len(op) >= 2 && (op[:2] == "<<" || op[:2] == ">&" || op[:2] == "<&" || op[:2] == ">>" || op[:2] == "<>" || op[:2] == ">|") {
		j++
	}
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	var wq shellScanner
	for j < len(line) && (!wq.inTopLevel() || !isShellSepOrSpace(line[j])) {
		j = wq.step(line, j)
	}
	return j, true
}
