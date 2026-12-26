// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"regexp"
	"strings"
)

type evalState struct {
	goflags         goflagsState
	cwd             string
	cwdDynamic      bool
	assignDynamic   bool
	shellChdir      string
	shellChdirDyn   bool
	preserveGoflags bool
	preserveCWD     bool
}

type preambleStatus int

const (
	preambleOK preambleStatus = iota
	preambleStopClean
	preambleError
)

type goflagsRunStatus int

const (
	goflagsRunMissing goflagsRunStatus = iota
	goflagsRunFound
	goflagsRunError
)

var goTestPrefilterRE = regexp.MustCompile(`(?s)(^|[\s/"'])go(["']?)\s.*test`)

type commandEvaluator struct {
	matcher *rustSelectorMatcher
}

func newCommandEvaluator(matcher *rustSelectorMatcher) *commandEvaluator {
	return &commandEvaluator{matcher: matcher}
}

func (e *commandEvaluator) commandListIsStale(command string, st *evalState) bool {
	stripped, ok := stripShellHeredocBodies(command)
	if !ok {
		return true
	}
	command = stripped

	scanCmd := strings.ReplaceAll(command, "\\\r\n", "")
	scanCmd = strings.ReplaceAll(scanCmd, "\\\n", "")
	if !strings.Contains(scanCmd, "GOFLAGS") && !goTestPrefilterRE.MatchString(scanCmd) {
		return false
	}

	command = unwrapShellGrouping(command)

	var firstOp, firstToken string
	if op, hasOp := firstShellOperator(command); hasOp {
		firstOp = op.op
		seg := command[:op.index]
		if toks, valid := tokenizeShellCommand(seg); valid && len(toks) > 0 {
			firstToken = toks[0].text
		}
	}

	if e.commandIsStale(command, st) {
		return true
	}

	if (firstToken == "true" && firstOp == "||") || (firstToken == "false" && firstOp == "&&") {
		return false
	}

	op, hasOp := firstShellOperator(command)
	if !hasOp {
		return false
	}
	segment := strings.TrimSpace(command[:op.index])
	if (strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}")) ||
		(strings.HasPrefix(segment, "(") && strings.HasSuffix(segment, ")")) {
		group := segment[1 : len(segment)-1]
		isSubshell := strings.HasPrefix(segment, "(")
		var saved evalState
		if isSubshell {
			saved = *st
		}
		st.preserveGoflags = true
		st.preserveCWD = true
		if e.commandListIsStale(group, st) {
			return true
		}
		if isSubshell {
			*st = saved
		}
	}

	tail := strings.TrimSpace(command[op.index+op.length:])
	if tail == "" {
		return false
	}
	if st.shellChdir != "" {
		st.cwd = st.shellChdir
		st.cwdDynamic = st.shellChdirDyn
	}
	st.preserveGoflags = true
	st.preserveCWD = true
	return e.commandListIsStale(tail, st)
}

func unwrapShellGrouping(command string) string {
	command = strings.TrimSpace(command)
	if strings.HasPrefix(command, "(") && strings.HasSuffix(command, ")") {
		return command[1 : len(command)-1]
	}
	if strings.HasPrefix(command, "{") && strings.HasSuffix(command, "}") {
		inner := strings.TrimSpace(command[1 : len(command)-1])
		return strings.TrimSuffix(inner, ";")
	}
	return command
}

func (e *commandEvaluator) commandIsStale(command string, st *evalState) bool {
	command = unwrapShellGrouping(command)

	if st.preserveGoflags {
		st.preserveGoflags = false
	} else {
		st.goflags.clear()
	}

	inheritedCWD := ""
	inheritedCWDDyn := false
	if st.preserveCWD {
		inheritedCWD = st.cwd
		inheritedCWDDyn = st.cwdDynamic
		st.preserveCWD = false
	}

	st.shellChdir = ""
	st.shellChdirDyn = false
	st.assignDynamic = false

	cmdAfterCD, cdDir, cdDyn, hadCD := extractShellChangeDirectory(command)
	if hadCD {
		command = cmdAfterCD
		st.shellChdir = cdDir
		st.shellChdirDyn = cdDyn
	}
	if inheritedCWD != "" {
		if st.shellChdir != "" {
			st.shellChdir = appendCWD(inheritedCWD, st.shellChdir)
		} else {
			st.shellChdir = inheritedCWD
		}
	}
	if inheritedCWDDyn {
		st.shellChdirDyn = true
	}

	command = strings.TrimSpace(command)
	if hasStatefulPreamble(command) {
		afterCmd, pStatus := e.shellCommandAfterPreamble(command, st)
		switch pStatus {
		case preambleOK:
		case preambleStopClean:
			return false
		default:
			return true
		}
		if afterCmd == command {
			return false
		}
		st.cwd = st.shellChdir
		st.cwdDynamic = st.shellChdirDyn
		st.preserveGoflags = true
		st.preserveCWD = true
		return e.commandIsStale(afterCmd, st)
	}

	tokens, valid := tokenizeShellCommand(command)
	if !valid {
		return invalidShellPrefixIsStale(st.shellChdir, st.shellChdirDyn)
	}

	if wrapperCmd, wrapperDyn, wrapperPrefix, ok := shellWrapperFromCommandPrefix(tokens, st); ok {
		if wrapperDyn {
			return true
		}
		st.goflags = wrapperPrefix.goflags
		st.assignDynamic = wrapperPrefix.assignDynamic
		if st.goflags.effective {
			st.goflags.exported = true
		}
		st.preserveGoflags = true
		st.cwd = st.shellChdir
		st.cwdDynamic = st.shellChdirDyn
		if wrapperPrefix.hasChdir {
			st.cwd = appendCWD(st.cwd, wrapperPrefix.chdir)
			if wrapperPrefix.chdirDynamic {
				st.cwdDynamic = true
			}
		}
		st.preserveCWD = true
		return e.commandListIsStale(wrapperCmd, st)
	}

	prefix := parseGoTestPrefix(tokens, st.goflags, st.assignDynamic)
	st.goflags = prefix.goflags
	st.assignDynamic = prefix.assignDynamic
	if prefix.status != prefixOK {
		if prefix.status == prefixUnsupported {
			return e.unsupportedEnvPrefixIsStale(prefix, st)
		}
		return false
	}

	hasChdir := prefix.hasChdir
	chdir := prefix.chdir
	chdirDynamic := prefix.chdirDynamic
	if st.shellChdir != "" {
		if hasChdir {
			chdir = appendCWD(st.shellChdir, chdir)
			if st.shellChdirDyn {
				chdirDynamic = true
			}
		} else {
			hasChdir = true
			chdir = st.shellChdir
			chdirDynamic = st.shellChdirDyn
		}
	} else if st.shellChdirDyn {
		hasChdir = true
		chdirDynamic = true
	}

	hasShellDynamicArg := false
	for i := 1; i < len(tokens); i++ {
		if tokens[i].shellExpansion {
			hasShellDynamicArg = true
			break
		}
	}

	var cwdCandidates []string
	var cwdParent, cwdChild []bool
	if hasChdir {
		if cands, ok := changeDirectoryCandidates(chdir, chdirDynamic); ok {
			cwdCandidates = cands
			cwdParent = make([]bool, len(cands))
			cwdChild = make([]bool, len(cands))
		} else {
			chdirDynamic = true
		}
	}

	var (
		selector               string
		selectorShellExpansion bool
		hasParent              bool
		hasInvalidParent       bool
		hasChild               bool
		hasRunFlag             bool
		hasShellDynamicPackage bool
		hasUnknownPattern      bool
		hasAmbiguousRelative   bool
		hasPackageArg          bool
		hasParentWithoutChild  bool
		packageArgs            = true
	)

	for i := prefix.argStart; i < len(tokens); i++ {
		tok := tokens[i]
		switch classifyGoTestFlag(tok.text) {
		case flagTerminator:
			packageArgs = false
			continue
		case flagRun:
			hasRunFlag = true
			if strings.Contains(tok.text, "=") {
				_, selector, _ = strings.Cut(tok.text, "=")
				selectorShellExpansion = tok.shellExpansion
			} else if i+1 < len(tokens) {
				selector = tokens[i+1].text
				selectorShellExpansion = tokens[i+1].shellExpansion
				i++
			}
			continue
		case flagValue:
			if !strings.Contains(tok.text, "=") {
				if i+1 < len(tokens) {
					i++
				} else {
					packageArgs = false
				}
			}
			continue
		case flagBoolean:
			continue
		case flagUnknown:
			packageArgs = false
			continue
		}

		if packageArgs {
			hasPackageArg = true
			if tok.shellExpansion {
				hasShellDynamicPackage = true
			} else {
				if strings.Contains(tok.text, "...") {
					hasUnknownPattern = true
				}
				if hasChdir {
					for ci, cand := range cwdCandidates {
						switch classifyPackageFromDirectory(cand, tok.text) {
						case pkgParent:
							cwdParent[ci] = true
						case pkgParentChild:
							cwdParent[ci] = true
							cwdChild[ci] = true
						case pkgChild:
							cwdChild[ci] = true
						}
					}
				} else if isRustParserPackage(tok.text) {
					hasChild = true
				} else if isRecursiveParentParserPackage(tok.text) {
					hasParent = true
					hasChild = true
				} else if isParentParserPackage(tok.text) {
					hasParent = true
					if tok.text == "internal/parser" {
						hasInvalidParent = true
					}
				} else if isAmbiguousRelativeParserPackage(tok.text) {
					hasAmbiguousRelative = true
				}
			}
		}
	}

	if hasChdir {
		if !hasPackageArg {
			for ci, cand := range cwdCandidates {
				switch classifyPackageFromDirectory(cand, ".") {
				case pkgParent:
					cwdParent[ci] = true
				case pkgParentChild:
					cwdParent[ci] = true
					cwdChild[ci] = true
				case pkgChild:
					cwdChild[ci] = true
				}
			}
		}
		for ci := range cwdCandidates {
			if cwdChild[ci] {
				hasChild = true
			}
			if cwdParent[ci] {
				hasParent = true
				if !cwdChild[ci] {
					hasParentWithoutChild = true
				}
			}
		}
	}

	if !hasRunFlag {
		gfSel, gfStatus := goflagsRunSelector(st.goflags)
		switch gfStatus {
		case goflagsRunFound:
			selector = gfSel
			hasRunFlag = true
		case goflagsRunError:
			if hasParent || hasChild || hasUnknownPattern || hasAmbiguousRelative || chdirDynamic {
				return true
			}
			return false
		default:
			return false
		}
	}

	if hasShellDynamicArg && (hasParent || hasShellDynamicPackage || chdirDynamic || hasUnknownPattern || hasAmbiguousRelative) {
		return true
	}
	if !hasParent && !hasUnknownPattern && !hasAmbiguousRelative && !chdirDynamic && (!st.assignDynamic || !hasChild) {
		return false
	}
	if selectorShellExpansion {
		return true
	}

	switch e.matcher.matchesRelocated(selector) {
	case selectorMatched:
		if st.assignDynamic && (hasParent || hasChild || hasUnknownPattern || hasAmbiguousRelative || chdirDynamic) {
			return true
		}
		if hasParentWithoutChild || hasAmbiguousRelative {
			return true
		}
		if hasUnknownPattern && !hasChild {
			return true
		}
		if hasChild && !hasInvalidParent {
			return false
		}
		return true
	case selectorError:
		return true
	}

	switch e.matcher.matchesLegacyCargo(selector) {
	case selectorMatched, selectorError:
		return true
	default:
		return false
	}
}

func invalidShellPrefixIsStale(shellChdir string, shellChdirDyn bool) bool {
	if shellChdir == "" || shellChdirDyn {
		return true
	}
	cands, ok := changeDirectoryCandidates(shellChdir, false)
	if !ok {
		return true
	}
	for _, cand := range cands {
		switch classifyPackageFromDirectory(cand, ".") {
		case pkgParent, pkgParentChild, pkgChild:
			return true
		}
	}
	return false
}

func goflagsRunSelector(gf goflagsState) (string, goflagsRunStatus) {
	if !gf.present || !gf.effective {
		return "", goflagsRunMissing
	}
	if gf.dynamic {
		return "", goflagsRunError
	}
	toks, valid := tokenizeShellCommand(gf.value)
	if !valid {
		return "", goflagsRunError
	}
	found := false
	selector := ""
	for _, tok := range toks {
		if classifyGoTestFlag(tok.text) != flagRun {
			continue
		}
		found = true
		if strings.Contains(tok.text, "=") {
			_, selector, _ = strings.Cut(tok.text, "=")
		} else {
			return "", goflagsRunError
		}
	}
	if !found {
		return "", goflagsRunMissing
	}
	if selector == "" {
		return "", goflagsRunError
	}
	return selector, goflagsRunFound
}
