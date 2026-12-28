// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import "strings"

func hasStatefulPreamble(command string) bool {
	op, ok := firstShellOperator(command)
	if !ok {
		return false
	}
	seg := command[:op.index]
	toks, valid := tokenizeShellCommand(seg)
	if !valid || len(toks) == 0 {
		return false
	}
	start := 0
	if toks[0].text == "export" {
		start = 1
		if start < len(toks) && toks[start].text == "--" {
			start++
		}
	} else if isShellAssignment(toks[0].text) {
		start = 0
	} else {
		return false
	}
	relevant := false
	for i := start; i < len(toks); i++ {
		t := toks[i].text
		if !isShellVarName(t) && !isShellAssignment(t) {
			return false
		}
		if start == 0 && !strings.Contains(t, "=") {
			return false
		}
		if t == "GOFLAGS" || strings.HasPrefix(t, "GOFLAGS=") || strings.HasPrefix(t, "GOFLAGS+=") {
			relevant = true
		}
	}
	return relevant
}

func shellWrapperFromCommandPrefix(tokens []shellToken, st *evalState) (wrapperCmd string, wrapperDyn bool, prefix goTestPrefixResult, ok bool) {
	n := len(tokens)
	shellIdx := -1
	for i := 0; i < n; i++ {
		if tokens[i].shellExpansion || !isShellExecutable(tokens[i].text) {
			continue
		}
		probe := make([]shellToken, 0, i+2)
		probe = append(probe, tokens[:i]...)
		probe = append(probe, shellToken{text: "go"}, shellToken{text: "test"})
		res := parseGoTestPrefix(probe, st.goflags, st.assignDynamic)
		if res.status == prefixOK {
			shellIdx = i
			prefix = res
			break
		}
	}
	if shellIdx < 0 {
		return "", false, goTestPrefixResult{}, false
	}
	for i := shellIdx + 1; i+1 < n; i++ {
		if !isDashCFlag(tokens[i].text) {
			continue
		}
		return tokens[i+1].text, tokens[i+1].shellExpansion, prefix, true
	}
	return "", false, goTestPrefixResult{}, false
}

func (e *commandEvaluator) shellCommandAfterPreamble(command string, st *evalState) (string, preambleStatus) {
	for {
		op, hasOp := firstShellOperator(command)
		if !hasOp {
			return command, preambleOK
		}
		seg := command[:op.index]
		tailIdx := op.index + op.length
		toks, valid := tokenizeShellCommand(seg)
		if !valid {
			return "", preambleError
		}
		first := ""
		if len(toks) > 0 {
			first = toks[0].text
		}

		switch {
		case first == "":
			trimmed := strings.TrimSpace(seg)
			if op.op != "\n" || (trimmed != "" && !strings.HasPrefix(trimmed, "#")) {
				return "", preambleError
			}
		case first == "unset":
			if op.op != ";" && op.op != "&&" && op.op != "\n" {
				return "", preambleError
			}
			if len(toks) < 2 {
				return "", preambleError
			}
			for i := 1; i < len(toks); i++ {
				if !isShellVarName(toks[i].text) {
					return "", preambleError
				}
				if toks[i].text == "GOFLAGS" {
					st.goflags.clear()
				}
			}
		case first == "cd":
			if op.op != ";" && op.op != "&&" && op.op != "\n" {
				return "", preambleError
			}
			if len(toks) != 2 {
				return "", preambleError
			}
			st.shellChdir = appendCWD(st.shellChdir, toks[1].text)
			if toks[1].shellExpansion {
				st.shellChdirDyn = true
			}
		case first == "export":
			savedGF := st.goflags
			savedDyn := st.assignDynamic
			if !recordExportPreamble(toks, st) {
				return "", preambleError
			}
			switch op.op {
			case ";", "&&", "\n":
			case "||":
				st.goflags = savedGF
				st.assignDynamic = savedDyn
				return "", preambleStopClean
			case "|", "&":
				st.goflags = savedGF
				st.assignDynamic = savedDyn
			default:
				return "", preambleError
			}
		case isShellAssignment(first):
			savedGF := st.goflags
			savedDyn := st.assignDynamic
			if !recordAssignmentPreamble(toks, st) {
				return "", preambleError
			}
			switch op.op {
			case ";", "&&", "\n":
			case "||":
				st.goflags = savedGF
				st.assignDynamic = savedDyn
				return "", preambleStopClean
			case "|", "&":
				st.goflags = savedGF
				st.assignDynamic = savedDyn
			default:
				return "", preambleError
			}
		case first == "exit":
			if op.op == "|" || op.op == "&" {
				return "", preambleError
			}
			return "", preambleStopClean
		case first == "true" || first == "false":
			skipNext := false
			switch op.op {
			case ";", "\n":
			case "&&":
				skipNext = first == "false"
			case "||":
				skipNext = first == "true"
			default:
				return "", preambleError
			}
			if skipNext {
				command = strings.TrimSpace(command[tailIdx:])
				nextOp, hasNext := firstShellOperator(command)
				if !hasNext {
					return "", preambleStopClean
				}
				if nextOp.op != ";" && nextOp.op != "\n" {
					return "", preambleError
				}
				tailIdx = nextOp.index + nextOp.length
			}
		default:
			return "", preambleError
		}
		command = strings.TrimSpace(command[tailIdx:])
	}
}

func recordExportPreamble(toks []shellToken, st *evalState) bool {
	for i := 1; i < len(toks); i++ {
		tok := toks[i]
		if i == 1 && tok.text == "--" {
			continue
		}
		if isShellAssignment(tok.text) {
			st.goflags.recordShellAssignment(tok.text, tok.shellExpansion)
			if strings.HasPrefix(tok.text, "GOFLAGS=") || strings.HasPrefix(tok.text, "GOFLAGS+=") {
				st.goflags.exported = true
				st.goflags.effective = true
			}
			if tok.shellExpansion {
				st.assignDynamic = true
			}
		} else if isShellVarName(tok.text) {
			if tok.text == "GOFLAGS" {
				st.goflags.exported = true
				st.goflags.effective = st.goflags.present
			}
		} else {
			return false
		}
	}
	return true
}

func recordAssignmentPreamble(toks []shellToken, st *evalState) bool {
	for _, tok := range toks {
		if !isShellAssignment(tok.text) {
			return false
		}
		st.goflags.recordShellAssignment(tok.text, tok.shellExpansion)
		if tok.shellExpansion {
			st.assignDynamic = true
		}
	}
	st.goflags.effective = st.goflags.exported
	return true
}
