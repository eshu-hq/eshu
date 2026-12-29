// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import "strings"

func (e *commandEvaluator) unsupportedEnvPrefixIsStale(prefix goTestPrefixResult, st *evalState) bool {
	wrapperCmd := ""
	wrapperDyn := false

	if prefix.envSplitString != "" {
		res, ok := parseEnvSplitString(prefix, st)
		if !ok {
			return true
		}
		if !res.envSplitExecGo {
			return false
		}
		prefix = res
		wrapperCmd = res.wrapperCommand
		wrapperDyn = res.wrapperDynamic
	}

	if wrapperCmd != "" {
		if wrapperDyn {
			return true
		}
		afterCmd, pStatus := e.shellCommandAfterPreamble(wrapperCmd, st)
		switch pStatus {
		case preambleOK:
		case preambleStopClean:
			return false
		default:
			return true
		}
		st.cwd = st.shellChdir
		st.cwdDynamic = st.shellChdirDyn
		if prefix.hasChdir {
			st.cwd = appendCWD(st.cwd, prefix.chdir)
			if prefix.chdirDynamic {
				st.cwdDynamic = true
			}
		}
		if st.goflags.effective {
			st.goflags.exported = true
		}
		st.preserveGoflags = true
		st.preserveCWD = true
		return e.commandIsStale(afterCmd, st)
	}

	return e.currentGoflagsIsRelevant(st.goflags)
}

func parseEnvSplitString(prefix goTestPrefixResult, st *evalState) (goTestPrefixResult, bool) {
	toks, valid := tokenizeShellCommand(prefix.envSplitString)
	if !valid {
		return prefix, false
	}
	n := len(toks)
	i := 0
	envChdir := ""
	envChdirDyn := false

	appendEnvDir := func(p string, dyn bool) {
		if p == "" {
			return
		}
		if prefix.hasChdir {
			prefix.chdir = appendCWD(prefix.chdir, p)
			if dyn {
				prefix.chdirDynamic = true
			}
		} else {
			prefix.hasChdir = true
			prefix.chdir = p
			prefix.chdirDynamic = dyn
		}
	}

	for i < n {
		for i < n {
			tok := toks[i]
			switch {
			case tok.text == "--":
				i++
				goto splitOptsDone
			case tok.text == "-" || tok.text == "--ignore-environment":
				st.goflags.clear()
				i++
			case tok.text == "-u" || tok.text == "--unset":
				i++
				if i >= n {
					return prefix, false
				}
				if toks[i].shellExpansion {
					st.goflags.present = true
					st.goflags.dynamic = true
				} else if toks[i].text == "GOFLAGS" {
					st.goflags.clear()
				}
				i++
			case strings.HasPrefix(tok.text, "-u=") || strings.HasPrefix(tok.text, "--unset="):
				_, name, _ := strings.Cut(tok.text, "=")
				if name == "GOFLAGS" {
					st.goflags.clear()
				}
				i++
			case tok.text == "-P":
				i += 2
				if i > n {
					return prefix, false
				}
			case strings.HasPrefix(tok.text, "-P") && len(tok.text) > 2:
				i++
			case tok.text == "-C" || tok.text == "--chdir":
				i++
				if i >= n {
					return prefix, false
				}
				envChdir = toks[i].text
				envChdirDyn = toks[i].shellExpansion
				i++
			case strings.HasPrefix(tok.text, "-C") && len(tok.text) > 2:
				envChdir = tok.text[2:]
				envChdirDyn = tok.shellExpansion
				i++
			case strings.HasPrefix(tok.text, "--chdir="):
				envChdir = strings.TrimPrefix(tok.text, "--chdir=")
				envChdirDyn = tok.shellExpansion
				i++
			case tok.text == "-S" || strings.HasPrefix(tok.text, "-S"):
				return prefix, false
			case strings.HasPrefix(tok.text, "-"):
				if applyEnvShortOptionCluster(tok.text, &st.goflags) != 0 {
					return prefix, false
				}
				i++
			default:
				goto splitOptsDone
			}
		}
	splitOptsDone:
		for i < n && isShellAssignment(toks[i].text) {
			st.goflags.recordCommandAssignment(toks[i].text, toks[i].shellExpansion)
			i++
		}
		if i >= n {
			break
		}
		appendEnvDir(envChdir, envChdirDyn)
		envChdir = ""
		envChdirDyn = false

		tok := toks[i]
		switch tok.text {
		case "env", "/usr/bin/env":
			i++
		case "time":
			i++
			if i >= n {
				return prefix, false
			}
			if toks[i].text == "-p" {
				i++
				if i >= n {
					return prefix, false
				}
			} else if strings.HasPrefix(toks[i].text, "-") {
				return prefix, false
			}
		case "go":
			var quoted []string
			dyn := false
			for j := i; j < n; j++ {
				quoted = append(quoted, shellQuoteToken(toks[j].text))
				if toks[j].shellExpansion {
					dyn = true
				}
			}
			prefix.wrapperCommand = strings.Join(quoted, " ")
			prefix.wrapperDynamic = dyn
			prefix.envSplitExecGo = true
			return prefix, true
		default:
			if !isShellExecutable(tok.text) {
				return prefix, true
			}
			for j := i + 1; j < n; j++ {
				if !isDashCFlag(toks[j].text) {
					continue
				}
				j++
				if j >= n {
					return prefix, false
				}
				prefix.wrapperCommand = toks[j].text
				prefix.wrapperDynamic = toks[j].shellExpansion
				prefix.envSplitExecGo = true
				break
			}
			return prefix, true
		}
	}
	return prefix, true
}

func (e *commandEvaluator) currentGoflagsIsRelevant(gf goflagsState) bool {
	sel, status := goflagsRunSelector(gf)
	switch status {
	case goflagsRunError:
		return true
	case goflagsRunMissing:
		return false
	}
	switch e.matcher.matchesRelocated(sel) {
	case selectorMatched, selectorError:
		return true
	}
	switch e.matcher.matchesLegacyCargo(sel) {
	case selectorMatched, selectorError:
		return true
	}
	return false
}
