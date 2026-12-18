// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflowimage

import (
	"regexp"
	"strings"
)

// wordPartKind classifies one piece of a shell word.
type wordPartKind int

const (
	// wordPartLiteral is text the shell passes through unchanged.
	wordPartLiteral wordPartKind = iota
	// wordPartShellVar is a `$NAME` or `${NAME}` parameter expansion.
	wordPartShellVar
	// wordPartGitHubExpr is a `${{ ... }}` expression GitHub evaluates
	// before the shell runs (inner text is trimmed).
	wordPartGitHubExpr
	// wordPartDynamic is any expansion Eshu cannot resolve statically:
	// command substitution, positional or special parameters, or
	// parameter-expansion operators such as `${NAME:-default}`.
	wordPartDynamic
)

type wordPart struct {
	kind wordPartKind
	text string
}

type shellWord []wordPart

var (
	shellIdentifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	githubEnvExprPattern   = regexp.MustCompile(`^env\.([A-Za-z_][A-Za-z0-9_]*)$`)
	shellAssignmentPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// splitCommandSegments splits a shell script on `&&`, `||`, `;`, `|`, and
// newlines outside quotes and `${{ ... }}` expressions. An unquoted `#` at a
// word start comments out the rest of the line.
func splitCommandSegments(command string) []string {
	var segments []string
	var current strings.Builder
	flush := func() {
		if trimmed := strings.TrimSpace(current.String()); trimmed != "" {
			segments = append(segments, trimmed)
		}
		current.Reset()
	}
	inSingle, inDouble := false, false
	atWordStart := true
	for i := 0; i < len(command); {
		if strings.HasPrefix(command[i:], "${{") {
			end := strings.Index(command[i+3:], "}}")
			if end < 0 {
				current.WriteString(command[i:])
				break
			}
			current.WriteString(command[i : i+3+end+2])
			i += 3 + end + 2
			atWordStart = false
			continue
		}
		ch := command[i]
		switch {
		case inSingle:
			current.WriteByte(ch)
			if ch == '\'' {
				inSingle = false
			}
			atWordStart = false
			i++
		case ch == '\'' && !inDouble:
			inSingle = true
			current.WriteByte(ch)
			atWordStart = false
			i++
		case ch == '"':
			inDouble = !inDouble
			current.WriteByte(ch)
			atWordStart = false
			i++
		case ch == '\\' && i+1 < len(command):
			current.WriteString(command[i : i+2])
			atWordStart = false
			i += 2
		case inDouble:
			current.WriteByte(ch)
			atWordStart = false
			i++
		case ch == '#' && atWordStart:
			for i < len(command) && command[i] != '\n' {
				i++
			}
		case (ch == '&' || ch == '|') && i+1 < len(command) && command[i+1] == ch:
			flush()
			atWordStart = true
			i += 2
		case ch == ';' || ch == '|' || ch == '\n':
			flush()
			atWordStart = true
			i++
		case ch == ' ' || ch == '\t' || ch == '\r':
			current.WriteByte(ch)
			atWordStart = true
			i++
		default:
			current.WriteByte(ch)
			atWordStart = false
			i++
		}
	}
	flush()
	return segments
}

// deployTargetResolver resolves deploy-command arguments in one workflow
// step against the step's static env scope.
type deployTargetResolver struct {
	env          *envScope
	script       string
	priorScripts []string
}

// lambdaUpdateTargets returns one row per `aws lambda update-function-code`
// command in the step's run script.
func (r deployTargetResolver) lambdaUpdateTargets(base DeployTarget) []DeployTarget {
	script := strings.ReplaceAll(r.script, "\\\r\n", " ")
	script = strings.ReplaceAll(script, "\\\n", " ")
	var out []DeployTarget
	for _, segment := range splitCommandSegments(script) {
		words := tokenizeShellWords(segment)
		args, ok := lambdaUpdateFunctionCodeArgs(words)
		if !ok {
			continue
		}
		out = append(out, r.classifyLambdaUpdateArgs(base, args))
	}
	return out
}

// lambdaUpdateFunctionCodeArgs returns the words after
// `aws lambda update-function-code` at command position (after only leading
// assignments or `command`/`env` prefixes), never after another command.
func lambdaUpdateFunctionCodeArgs(words []shellWord) ([]shellWord, bool) {
	i := 0
	for i < len(words) {
		literal := literalWord(words[i])
		if literal == "command" || literal == "env" || isAssignmentWord(words[i]) {
			i++
			continue
		}
		break
	}
	if i+2 < len(words) &&
		literalWord(words[i]) == "aws" &&
		literalWord(words[i+1]) == "lambda" &&
		literalWord(words[i+2]) == "update-function-code" {
		return words[i+3:], true
	}
	return nil, false
}

// isAssignmentWord reports whether the word starts with a `NAME=` shell
// assignment prefix.
func isAssignmentWord(word shellWord) bool {
	return len(word) > 0 && word[0].kind == wordPartLiteral &&
		shellAssignmentPattern.MatchString(word[0].text)
}

func (r deployTargetResolver) classifyLambdaUpdateArgs(base DeployTarget, args []shellWord) DeployTarget {
	if region, hasRegion, regionOK := r.resolveFlag(args, "--region"); hasRegion {
		if !regionOK {
			base.EvidenceClass = EvidenceClassDeployTargetUnresolved
			base.Reason = DeployTargetReasonFunctionNameDynamic
			base.TargetRegion = ""
			return base
		}
		if awsRegionPattern.MatchString(region) {
			base.TargetRegion = region
		}
	}
	value, hasFunction, functionOK := r.resolveFlag(args, "--function-name")
	if !hasFunction {
		base.EvidenceClass = EvidenceClassDeployTargetUnresolved
		base.Reason = DeployTargetReasonFunctionNameMissing
		base.TargetRegion = ""
		return base
	}
	if !functionOK {
		base.EvidenceClass = EvidenceClassDeployTargetUnresolved
		base.Reason = DeployTargetReasonFunctionNameDynamic
		base.TargetRegion = ""
		return base
	}
	target := classifyLambdaFunctionTarget(base, value)
	if target.EvidenceClass == EvidenceClassDeployTarget && base.TargetRegion != "" {
		// A full ARN names its own region; a conflicting --region literal
		// makes the command self-contradictory, so fail closed.
		if target.TargetRegion != "" && target.TargetRegion != base.TargetRegion {
			target.EvidenceClass = EvidenceClassDeployTargetUnresolved
			target.Reason = DeployTargetReasonFunctionNameInvalid
			target.TargetName, target.TargetAccountID, target.TargetRegion = "", "", ""
			return target
		}
		target.TargetRegion = base.TargetRegion
	}
	return target
}

// resolveFlag resolves every `--flag` occurrence in args; ok only when all
// resolve statically to one value, because a later dynamic or conflicting
// occurrence overrides an earlier static one in the real CLI.
func (r deployTargetResolver) resolveFlag(args []shellWord, flag string) (value string, present bool, ok bool) {
	values := flagValues(args, flag)
	if len(values) == 0 {
		return "", false, true
	}
	for _, word := range values {
		resolved, resolvedOK := r.resolveWord(word)
		if !resolvedOK {
			return "", true, false
		}
		if !present {
			value, present = resolved, true
			continue
		}
		if resolved != value {
			return "", true, false
		}
	}
	return value, true, true
}

// flagValues returns the value word of every `--flag value` or `--flag=value`
// occurrence in args, in order.
func flagValues(args []shellWord, flag string) []shellWord {
	var values []shellWord
	for i, word := range args {
		if literalWord(word) == flag {
			if i+1 < len(args) {
				values = append(values, args[i+1])
			}
			continue
		}
		if len(word) > 0 && word[0].kind == wordPartLiteral && strings.HasPrefix(word[0].text, flag+"=") {
			rest := append(shellWord{{kind: wordPartLiteral, text: strings.TrimPrefix(word[0].text, flag+"=")}}, word[1:]...)
			values = append(values, rest)
		}
	}
	return values
}

// literalWord returns the word's text when it is entirely literal, or "".
func literalWord(word shellWord) string {
	var builder strings.Builder
	for _, part := range word {
		if part.kind != wordPartLiteral {
			return ""
		}
		builder.WriteString(part.text)
	}
	return builder.String()
}

// resolveWord expands a word using only static env literals. It returns
// false for any dynamic part, unbound variable, or variable the script (or an
// earlier step through $GITHUB_ENV) may rebind.
func (r deployTargetResolver) resolveWord(word shellWord) (string, bool) {
	var builder strings.Builder
	for _, part := range word {
		switch part.kind {
		case wordPartLiteral:
			builder.WriteString(part.text)
		case wordPartShellVar:
			value, ok := r.resolveVariable(part.text)
			if !ok {
				return "", false
			}
			builder.WriteString(value)
		case wordPartGitHubExpr:
			match := githubEnvExprPattern.FindStringSubmatch(part.text)
			if match == nil {
				return "", false
			}
			// GitHub evaluates ${{ env.NAME }} from the YAML env context
			// before the shell runs, so script-local reassignment cannot
			// change it; $GITHUB_ENV writes from earlier steps still can.
			if r.priorStepsRebind(match[1]) {
				return "", false
			}
			value, static := r.env.lookup(match[1])
			if !static {
				return "", false
			}
			builder.WriteString(value)
		default:
			return "", false
		}
	}
	return builder.String(), true
}

func (r deployTargetResolver) resolveVariable(name string) (string, bool) {
	if scriptRebindsVariable(r.script, name) || r.priorStepsRebind(name) {
		return "", false
	}
	value, static := r.env.lookup(name)
	if !static {
		return "", false
	}
	return value, true
}

func (r deployTargetResolver) priorStepsRebind(name string) bool {
	for _, prior := range r.priorScripts {
		if strings.Contains(prior, "GITHUB_ENV") &&
			(strings.Contains(prior, name+"=") || strings.Contains(prior, name+"<<")) {
			return true
		}
	}
	return false
}

// scriptRebindsVariable reports whether the script may assign name before
// using it (plain/export/local/declare/readonly assignment, read, or for).
func scriptRebindsVariable(script string, name string) bool {
	quoted := regexp.QuoteMeta(name)
	patterns := []string{
		// NAME=..., export NAME=..., declare -x NAME=..., NAME+=...
		`(^|[\s;&|(])((export|local|readonly|typeset)[ \t]+|declare([ \t]+-[A-Za-z]+)*[ \t]+)?` + quoted + `(\[[^\]]*\])?\+?=`,
		// read [-opts] ... NAME on one line.
		`(^|[\s;&|(])read([ \t]+[^ \t\n;&|]+)*[ \t]+` + quoted + `([ \t\n;&|]|$)`,
		// for NAME in ...
		`(^|[\s;&|(])for[ \t]+` + quoted + `[ \t\n;]`,
		// source FILE / . FILE at command position may bind anything.
		`(^|\n|[;&|(])[ \t]*(source|\.)[ \t]+[^ \t\n]`,
	}
	for _, pattern := range patterns {
		if regexp.MustCompile(pattern).MatchString(script) {
			return true
		}
	}
	return false
}

// tokenizeShellWords splits one command segment into words, tracking quote
// context so single-quoted text never expands while `${{ }}` expressions
// (evaluated by GitHub before the shell) are recognized in every context.
func tokenizeShellWords(segment string) []shellWord {
	t := shellTokenizer{}
	inSingle, inDouble := false, false
	for i := 0; i < len(segment); {
		if strings.HasPrefix(segment[i:], "${{") {
			end := strings.Index(segment[i+3:], "}}")
			if end < 0 {
				t.add(wordPartDynamic, segment[i:])
				break
			}
			t.add(wordPartGitHubExpr, strings.TrimSpace(segment[i+3:i+3+end]))
			i += 3 + end + 2
			continue
		}
		ch := segment[i]
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
				t.started = true
			} else {
				t.literal(ch)
			}
			i++
		case ch == '\'' && !inDouble:
			inSingle = true
			t.started = true
			i++
		case ch == '"':
			inDouble = !inDouble
			t.started = true
			i++
		case ch == '\\' && i+1 < len(segment):
			t.literal(segment[i+1])
			i += 2
		case ch == '`':
			end := strings.IndexByte(segment[i+1:], '`')
			t.add(wordPartDynamic, "`")
			if end < 0 {
				i = len(segment)
			} else {
				i += end + 2
			}
		case ch == '$':
			i = t.dollar(segment, i)
		case (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') && !inDouble:
			t.flush()
			i++
		default:
			t.literal(ch)
			i++
		}
	}
	t.flush()
	return t.words
}

type shellTokenizer struct {
	words   []shellWord
	current shellWord
	buf     strings.Builder
	started bool
}

func (t *shellTokenizer) literal(ch byte) {
	t.buf.WriteByte(ch)
	t.started = true
}

func (t *shellTokenizer) flushLiteral() {
	if t.buf.Len() > 0 {
		t.current = append(t.current, wordPart{kind: wordPartLiteral, text: t.buf.String()})
		t.buf.Reset()
	}
}

func (t *shellTokenizer) add(kind wordPartKind, text string) {
	t.flushLiteral()
	t.current = append(t.current, wordPart{kind: kind, text: text})
	t.started = true
}

func (t *shellTokenizer) flush() {
	t.flushLiteral()
	if t.started || len(t.current) > 0 {
		if len(t.current) == 0 {
			t.current = shellWord{{kind: wordPartLiteral, text: ""}}
		}
		t.words = append(t.words, t.current)
	}
	t.current = nil
	t.started = false
}

// dollar consumes one `$` expansion starting at i and returns the next index.
func (t *shellTokenizer) dollar(segment string, i int) int {
	if i+1 >= len(segment) {
		t.literal('$')
		return i + 1
	}
	next := segment[i+1]
	switch {
	case next == '{':
		end := strings.IndexByte(segment[i+2:], '}')
		if end < 0 {
			t.add(wordPartDynamic, segment[i:])
			return len(segment)
		}
		inner := segment[i+2 : i+2+end]
		if shellIdentifierPattern.MatchString(inner) {
			t.add(wordPartShellVar, inner)
		} else {
			t.add(wordPartDynamic, inner)
		}
		return i + 2 + end + 1
	case next == '(':
		depth := 0
		j := i + 1
		for ; j < len(segment); j++ {
			if segment[j] == '(' {
				depth++
			} else if segment[j] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		t.add(wordPartDynamic, "$(")
		return j + 1
	case next == '_' || (next >= 'A' && next <= 'Z') || (next >= 'a' && next <= 'z'):
		j := i + 1
		for j < len(segment) && isShellIdentifierByte(segment[j]) {
			j++
		}
		t.add(wordPartShellVar, segment[i+1:j])
		return j
	default:
		t.add(wordPartDynamic, segment[i:i+2])
		return i + 2
	}
}

func isShellIdentifierByte(ch byte) bool {
	return ch == '_' || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
}
