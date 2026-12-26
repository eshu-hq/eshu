// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"path"
	"strings"
)

func applyEnvShortOptionCluster(tok string, gf *goflagsState) int {
	cluster := strings.TrimPrefix(tok, "-")
	if cluster == "" {
		return 1
	}
	for i := 0; i < len(cluster); i++ {
		switch cluster[i] {
		case '0', 'i', 'v':
		default:
			return 1
		}
	}
	for i := 0; i < len(cluster); i++ {
		switch cluster[i] {
		case '0':
			return 2
		case 'i':
			gf.clear()
		case 'v':
		}
	}
	return 0
}

func parseGoChangeDirAt(tokens []shellToken, idx int) (dir string, dynamic bool, nextIdx int, ok bool) {
	tok := tokens[idx]
	switch {
	case tok.text == "-C" || tok.text == "--C":
		if idx+1 >= len(tokens) {
			return "", false, idx, false
		}
		dir = tokens[idx+1].text
		dynamic = tok.shellExpansion || tokens[idx+1].shellExpansion
		nextIdx = idx + 2
	case strings.HasPrefix(tok.text, "-C=") || strings.HasPrefix(tok.text, "--C="):
		_, dir, _ = strings.Cut(tok.text, "=")
		dynamic = tok.shellExpansion
		nextIdx = idx + 1
	default:
		return "", false, idx, false
	}
	return dir, dynamic, nextIdx, dir != ""
}

func parseGoTestPrefix(tokens []shellToken, initialGF goflagsState, initialAssignDynamic bool) goTestPrefixResult {
	res := goTestPrefixResult{
		goflags:       initialGF,
		assignDynamic: initialAssignDynamic,
	}
	res.goflags.effective = res.goflags.exported

	n := len(tokens)
	if n < 2 {
		res.status = prefixNotGo
		return res
	}

	idx := 0
	recordAssignments := func() {
		for idx < n && isShellAssignment(tokens[idx].text) {
			res.goflags.recordCommandAssignment(tokens[idx].text, tokens[idx].shellExpansion)
			if tokens[idx].shellExpansion {
				res.assignDynamic = true
			}
			idx++
		}
	}

	var envChdir string
	envChdirDynamic := false

	applyEnvChdir := func(p string, dyn bool) {
		if p == "" {
			return
		}
		if res.hasChdir {
			res.chdir = appendCWD(p, res.chdir)
			if dyn {
				res.chdirDynamic = true
			}
		} else {
			res.hasChdir = true
			res.chdir = p
			res.chdirDynamic = dyn
		}
	}

	recordAssignments()
	for idx < n {
		switch tokens[idx].text {
		case "time":
			idx++
			if idx >= n {
				res.status = prefixUnsupported
				return res
			}
			if tokens[idx].text == "-p" {
				idx++
				if idx >= n {
					res.status = prefixUnsupported
					return res
				}
			} else if strings.HasPrefix(tokens[idx].text, "-") {
				res.status = prefixUnsupported
				return res
			}
		case "env", "/usr/bin/env":
			idx++
			envDir := ""
			envDirDynamic := false
			envSplit := false
			for idx < n {
				tok := tokens[idx]
				switch {
				case tok.text == "--":
					idx++
					goto envDone
				case tok.text == "-" || tok.text == "-i" || tok.text == "--ignore-environment":
					res.goflags.clear()
					idx++
				case tok.text == "-v":
					idx++
				case tok.text == "-P":
					idx++
					if idx >= n {
						res.status = prefixUnsupported
						return res
					}
					idx++
				case strings.HasPrefix(tok.text, "-P") && len(tok.text) > 2:
					idx++
				case tok.text == "-C" || tok.text == "--chdir":
					idx++
					if idx >= n {
						res.status = prefixUnsupported
						return res
					}
					envDir = tokens[idx].text
					envDirDynamic = tokens[idx].shellExpansion
					idx++
				case strings.HasPrefix(tok.text, "-C") && len(tok.text) > 2:
					envDir = tok.text[2:]
					envDirDynamic = tok.shellExpansion
					idx++
				case strings.HasPrefix(tok.text, "--chdir="):
					envDir = strings.TrimPrefix(tok.text, "--chdir=")
					envDirDynamic = tok.shellExpansion
					idx++
				case tok.text == "-S":
					idx++
					if idx >= n {
						res.status = prefixUnsupported
						return res
					}
					res.envSplitString = tokens[idx].text
					envSplit = true
					goto envDone
				case strings.HasPrefix(tok.text, "-S") && len(tok.text) > 2:
					res.envSplitString = tok.text[2:]
					envSplit = true
					goto envDone
				case tok.text == "-u" || tok.text == "--unset":
					idx++
					if idx >= n {
						res.status = prefixNotGo
						return res
					}
					if tokens[idx].shellExpansion {
						res.goflags.present = true
						res.goflags.dynamic = true
					} else if tokens[idx].text == "GOFLAGS" {
						res.goflags.clear()
					}
					idx++
				case strings.HasPrefix(tok.text, "-u=") || strings.HasPrefix(tok.text, "--unset="):
					_, name, _ := strings.Cut(tok.text, "=")
					if tok.shellExpansion {
						res.goflags.present = true
						res.goflags.dynamic = true
					} else if name == "GOFLAGS" {
						res.goflags.clear()
					}
					idx++
				case strings.HasPrefix(tok.text, "-"):
					if applyEnvShortOptionCluster(tok.text, &res.goflags) != 0 {
						res.status = prefixUnsupported
						return res
					}
					idx++
				default:
					goto envDone
				}
			}
		envDone:
			if envDir != "" {
				envChdir = appendCWD(envChdir, envDir)
				if envDirDynamic {
					envChdirDynamic = true
				}
			}
			if envSplit {
				applyEnvChdir(envChdir, envChdirDynamic)
				res.status = prefixUnsupported
				return res
			}
		case "command":
			idx++
			if idx >= n {
				res.status = prefixNotGo
				return res
			}
			if tokens[idx].text == "-p" {
				idx++
				if idx >= n {
					res.status = prefixNotGo
					return res
				}
			}
			if tokens[idx].text == "--" {
				idx++
				if idx >= n {
					res.status = prefixNotGo
					return res
				}
			} else if strings.HasPrefix(tokens[idx].text, "-") {
				res.status = prefixUnsupported
				return res
			}
		case "exec":
			idx++
			if idx >= n {
				res.status = prefixNotGo
				return res
			}
			for idx < n {
				switch tokens[idx].text {
				case "-c", "-cl", "-lc":
					res.goflags.clear()
					idx++
				case "-l":
					idx++
				case "-a":
					idx++
					if idx >= n {
						res.status = prefixUnsupported
						return res
					}
					idx++
				default:
					goto execDone
				}
			}
		execDone:
			if idx >= n {
				res.status = prefixNotGo
				return res
			}
			if tokens[idx].text == "--" {
				idx++
				if idx >= n {
					res.status = prefixNotGo
					return res
				}
			} else if strings.HasPrefix(tokens[idx].text, "-") {
				res.status = prefixUnsupported
				return res
			}
		default:
			goto prefixDone
		}
		recordAssignments()
	}

prefixDone:
	if idx >= n || path.Base(tokens[idx].text) != "go" {
		res.status = prefixNotGo
		return res
	}
	idx++
	if idx >= n {
		res.status = prefixNotGo
		return res
	}

	if dir, dyn, next, ok := parseGoChangeDirAt(tokens, idx); ok {
		res.hasChdir = true
		res.chdir = dir
		res.chdirDynamic = dyn
		idx = next
		if idx >= n || tokens[idx].text != "test" {
			res.status = prefixNotGo
			return res
		}
		idx++
	} else if tokens[idx].text == "test" {
		idx++
		if idx < n {
			if dir, dyn, next, ok := parseGoChangeDirAt(tokens, idx); ok {
				res.hasChdir = true
				res.chdir = dir
				res.chdirDynamic = dyn
				idx = next
			}
		}
	} else {
		res.status = prefixNotGo
		return res
	}

	applyEnvChdir(envChdir, envChdirDynamic)
	res.argStart = idx
	res.status = prefixOK
	return res
}
