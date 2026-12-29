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

type goTestArgsScan struct {
	selector               string
	selectorShellExpansion bool
	hasParent              bool
	hasInvalidParent       bool
	hasChild               bool
	hasRunFlag             bool
	hasShellDynamicArg     bool
	hasShellDynamicPackage bool
	hasUnknownPattern      bool
	hasAmbiguousRelative   bool
	hasParentWithoutChild  bool
	chdirDynamic           bool
}

func (e *commandEvaluator) commandIsStale(command string, st *evalState) bool {
	command = prepareCommandChdir(command, st)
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
		return e.evalShellWrapper(wrapperCmd, wrapperDyn, wrapperPrefix, st)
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

	args := e.scanGoTestArgs(tokens, prefix, st)
	return e.evalGoTestArgs(args, st)
}

func prepareCommandChdir(command string, st *evalState) string {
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

	if cmdAfterCD, cdDir, cdDyn, hadCD := extractShellChangeDirectory(command); hadCD {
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

	return strings.TrimSpace(command)
}

func (e *commandEvaluator) evalShellWrapper(wrapperCmd string, wrapperDyn bool, wrapperPrefix goTestPrefixResult, st *evalState) bool {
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

func resolveEffectiveChdir(prefix goTestPrefixResult, st *evalState) (hasChdir bool, chdir string, chdirDynamic bool) {
	hasChdir = prefix.hasChdir
	chdir = prefix.chdir
	chdirDynamic = prefix.chdirDynamic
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
	return hasChdir, chdir, chdirDynamic
}

func recordCWDPackageClass(cwdCandidates []string, pkg string, cwdParent, cwdChild []bool) {
	for ci, cand := range cwdCandidates {
		switch classifyPackageFromDirectory(cand, pkg) {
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

func (e *commandEvaluator) scanGoTestArgs(tokens []shellToken, prefix goTestPrefixResult, st *evalState) goTestArgsScan {
	hasChdir, chdir, chdirDynamic := resolveEffectiveChdir(prefix, st)

	var args goTestArgsScan
	for i := 1; i < len(tokens); i++ {
		if tokens[i].shellExpansion {
			args.hasShellDynamicArg = true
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
	args.chdirDynamic = chdirDynamic

	hasPackageArg := false
	packageArgs := true
	for i := prefix.argStart; i < len(tokens); i++ {
		tok := tokens[i]
		switch classifyGoTestFlag(tok.text) {
		case flagTerminator:
			packageArgs = false
			continue
		case flagRun:
			args.hasRunFlag = true
			if strings.Contains(tok.text, "=") {
				_, args.selector, _ = strings.Cut(tok.text, "=")
				args.selectorShellExpansion = tok.shellExpansion
			} else if i+1 < len(tokens) {
				args.selector = tokens[i+1].text
				args.selectorShellExpansion = tokens[i+1].shellExpansion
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

		if !packageArgs {
			continue
		}
		hasPackageArg = true
		if tok.shellExpansion {
			args.hasShellDynamicPackage = true
			continue
		}
		if strings.Contains(tok.text, "...") {
			args.hasUnknownPattern = true
		}
		if hasChdir {
			recordCWDPackageClass(cwdCandidates, tok.text, cwdParent, cwdChild)
		} else if isRustParserPackage(tok.text) {
			args.hasChild = true
		} else if isRecursiveParentParserPackage(tok.text) {
			args.hasParent = true
			args.hasChild = true
		} else if isParentParserPackage(tok.text) {
			args.hasParent = true
			if tok.text == "internal/parser" {
				args.hasInvalidParent = true
			}
		} else if isAmbiguousRelativeParserPackage(tok.text) {
			args.hasAmbiguousRelative = true
		}
	}

	if hasChdir {
		if !hasPackageArg {
			recordCWDPackageClass(cwdCandidates, ".", cwdParent, cwdChild)
		}
		for ci := range cwdCandidates {
			if cwdChild[ci] {
				args.hasChild = true
			}
			if cwdParent[ci] {
				args.hasParent = true
				if !cwdChild[ci] {
					args.hasParentWithoutChild = true
				}
			}
		}
	}

	return args
}

func (e *commandEvaluator) evalGoTestArgs(args goTestArgsScan, st *evalState) bool {
	if !args.hasRunFlag {
		gfSel, gfStatus := goflagsRunSelector(st.goflags)
		switch gfStatus {
		case goflagsRunFound:
			args.selector = gfSel
		case goflagsRunError:
			return args.hasParent || args.hasChild || args.hasUnknownPattern || args.hasAmbiguousRelative || args.chdirDynamic
		default:
			return false
		}
	}

	if args.hasShellDynamicArg && (args.hasParent || args.hasShellDynamicPackage || args.chdirDynamic || args.hasUnknownPattern || args.hasAmbiguousRelative) {
		return true
	}
	if !args.hasParent && !args.hasUnknownPattern && !args.hasAmbiguousRelative && !args.chdirDynamic && (!st.assignDynamic || !args.hasChild) {
		return false
	}
	if args.selectorShellExpansion {
		return true
	}

	switch e.matcher.matchesRelocated(args.selector) {
	case selectorMatched:
		if st.assignDynamic && (args.hasParent || args.hasChild || args.hasUnknownPattern || args.hasAmbiguousRelative || args.chdirDynamic) {
			return true
		}
		if args.hasParentWithoutChild || args.hasAmbiguousRelative {
			return true
		}
		if args.hasUnknownPattern && !args.hasChild {
			return true
		}
		if args.hasChild && !args.hasInvalidParent {
			return false
		}
		return true
	case selectorError:
		return true
	}

	switch e.matcher.matchesLegacyCargo(args.selector) {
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
