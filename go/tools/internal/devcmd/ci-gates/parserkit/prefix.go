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

type goTestPrefixParser struct {
	tokens          []shellToken
	idx             int
	envChdir        string
	envChdirDynamic bool
	res             goTestPrefixResult
}

func parseGoTestPrefix(tokens []shellToken, initialGF goflagsState, initialAssignDynamic bool) goTestPrefixResult {
	p := goTestPrefixParser{
		tokens: tokens,
		res: goTestPrefixResult{
			goflags:       initialGF,
			assignDynamic: initialAssignDynamic,
		},
	}
	p.res.goflags.effective = p.res.goflags.exported

	if len(tokens) < 2 {
		p.res.status = prefixNotGo
		return p.res
	}

	p.recordAssignments()
prefixLoop:
	for p.idx < len(p.tokens) {
		var ok bool
		switch p.tokens[p.idx].text {
		case "time":
			ok = p.parseTimePrefix()
		case "env", "/usr/bin/env":
			ok = p.parseEnvPrefix()
		case "command":
			ok = p.parseCommandPrefix()
		case "exec":
			ok = p.parseExecPrefix()
		default:
			break prefixLoop
		}
		if !ok {
			return p.res
		}
		p.recordAssignments()
	}

	if !p.parseGoTestSubcommand() {
		return p.res
	}
	p.applyEnvChdir()
	p.res.argStart = p.idx
	p.res.status = prefixOK
	return p.res
}

func (p *goTestPrefixParser) recordAssignments() {
	for p.idx < len(p.tokens) && isShellAssignment(p.tokens[p.idx].text) {
		p.res.goflags.recordCommandAssignment(p.tokens[p.idx].text, p.tokens[p.idx].shellExpansion)
		if p.tokens[p.idx].shellExpansion {
			p.res.assignDynamic = true
		}
		p.idx++
	}
}

func (p *goTestPrefixParser) applyEnvChdir() {
	if p.envChdir == "" {
		return
	}
	if p.res.hasChdir {
		p.res.chdir = appendCWD(p.envChdir, p.res.chdir)
		if p.envChdirDynamic {
			p.res.chdirDynamic = true
		}
	} else {
		p.res.hasChdir = true
		p.res.chdir = p.envChdir
		p.res.chdirDynamic = p.envChdirDynamic
	}
}

func (p *goTestPrefixParser) parseTimePrefix() bool {
	n := len(p.tokens)
	p.idx++
	if p.idx >= n {
		p.res.status = prefixUnsupported
		return false
	}
	if p.tokens[p.idx].text == "-p" {
		p.idx++
		if p.idx >= n {
			p.res.status = prefixUnsupported
			return false
		}
	} else if strings.HasPrefix(p.tokens[p.idx].text, "-") {
		p.res.status = prefixUnsupported
		return false
	}
	return true
}

func (p *goTestPrefixParser) parseEnvPrefix() bool {
	n := len(p.tokens)
	p.idx++
	envDir := ""
	envDirDynamic := false
	envSplit := false

envLoop:
	for p.idx < n {
		tok := p.tokens[p.idx]
		switch {
		case tok.text == "--":
			p.idx++
			break envLoop
		case tok.text == "-" || tok.text == "-i" || tok.text == "--ignore-environment":
			p.res.goflags.clear()
			p.idx++
		case tok.text == "-v":
			p.idx++
		case tok.text == "-P":
			p.idx++
			if p.idx >= n {
				p.res.status = prefixUnsupported
				return false
			}
			p.idx++
		case strings.HasPrefix(tok.text, "-P") && len(tok.text) > 2:
			p.idx++
		case tok.text == "-C" || tok.text == "--chdir":
			p.idx++
			if p.idx >= n {
				p.res.status = prefixUnsupported
				return false
			}
			envDir = p.tokens[p.idx].text
			envDirDynamic = p.tokens[p.idx].shellExpansion
			p.idx++
		case strings.HasPrefix(tok.text, "-C") && len(tok.text) > 2:
			envDir = tok.text[2:]
			envDirDynamic = tok.shellExpansion
			p.idx++
		case strings.HasPrefix(tok.text, "--chdir="):
			envDir = strings.TrimPrefix(tok.text, "--chdir=")
			envDirDynamic = tok.shellExpansion
			p.idx++
		case tok.text == "-S":
			p.idx++
			if p.idx >= n {
				p.res.status = prefixUnsupported
				return false
			}
			p.res.envSplitString = p.tokens[p.idx].text
			envSplit = true
			break envLoop
		case strings.HasPrefix(tok.text, "-S") && len(tok.text) > 2:
			p.res.envSplitString = tok.text[2:]
			envSplit = true
			break envLoop
		case tok.text == "-u" || tok.text == "--unset":
			p.idx++
			if p.idx >= n {
				p.res.status = prefixNotGo
				return false
			}
			if p.tokens[p.idx].shellExpansion {
				p.res.goflags.present = true
				p.res.goflags.dynamic = true
			} else if p.tokens[p.idx].text == "GOFLAGS" {
				p.res.goflags.clear()
			}
			p.idx++
		case strings.HasPrefix(tok.text, "-u=") || strings.HasPrefix(tok.text, "--unset="):
			_, name, _ := strings.Cut(tok.text, "=")
			if tok.shellExpansion {
				p.res.goflags.present = true
				p.res.goflags.dynamic = true
			} else if name == "GOFLAGS" {
				p.res.goflags.clear()
			}
			p.idx++
		case strings.HasPrefix(tok.text, "-"):
			if applyEnvShortOptionCluster(tok.text, &p.res.goflags) != 0 {
				p.res.status = prefixUnsupported
				return false
			}
			p.idx++
		default:
			break envLoop
		}
	}

	if envDir != "" {
		p.envChdir = appendCWD(p.envChdir, envDir)
		if envDirDynamic {
			p.envChdirDynamic = true
		}
	}
	if envSplit {
		p.applyEnvChdir()
		p.res.status = prefixUnsupported
		return false
	}
	return true
}

func (p *goTestPrefixParser) parseCommandPrefix() bool {
	n := len(p.tokens)
	p.idx++
	if p.idx >= n {
		p.res.status = prefixNotGo
		return false
	}
	if p.tokens[p.idx].text == "-p" {
		p.idx++
		if p.idx >= n {
			p.res.status = prefixNotGo
			return false
		}
	}
	if p.tokens[p.idx].text == "--" {
		p.idx++
		if p.idx >= n {
			p.res.status = prefixNotGo
			return false
		}
	} else if strings.HasPrefix(p.tokens[p.idx].text, "-") {
		p.res.status = prefixUnsupported
		return false
	}
	return true
}

func (p *goTestPrefixParser) parseExecPrefix() bool {
	n := len(p.tokens)
	p.idx++
	if p.idx >= n {
		p.res.status = prefixNotGo
		return false
	}
execLoop:
	for p.idx < n {
		switch p.tokens[p.idx].text {
		case "-c", "-cl", "-lc":
			p.res.goflags.clear()
			p.idx++
		case "-l":
			p.idx++
		case "-a":
			p.idx++
			if p.idx >= n {
				p.res.status = prefixUnsupported
				return false
			}
			p.idx++
		default:
			break execLoop
		}
	}
	if p.idx >= n {
		p.res.status = prefixNotGo
		return false
	}
	if p.tokens[p.idx].text == "--" {
		p.idx++
		if p.idx >= n {
			p.res.status = prefixNotGo
			return false
		}
	} else if strings.HasPrefix(p.tokens[p.idx].text, "-") {
		p.res.status = prefixUnsupported
		return false
	}
	return true
}

func (p *goTestPrefixParser) parseGoTestSubcommand() bool {
	n := len(p.tokens)
	if p.idx >= n || path.Base(p.tokens[p.idx].text) != "go" {
		p.res.status = prefixNotGo
		return false
	}
	p.idx++
	if p.idx >= n {
		p.res.status = prefixNotGo
		return false
	}

	if dir, dyn, next, ok := parseGoChangeDirAt(p.tokens, p.idx); ok {
		p.res.hasChdir = true
		p.res.chdir = dir
		p.res.chdirDynamic = dyn
		p.idx = next
		if p.idx >= n || p.tokens[p.idx].text != "test" {
			p.res.status = prefixNotGo
			return false
		}
		p.idx++
	} else if p.tokens[p.idx].text == "test" {
		p.idx++
		if p.idx < n {
			if dir, dyn, next, ok := parseGoChangeDirAt(p.tokens, p.idx); ok {
				p.res.hasChdir = true
				p.res.chdir = dir
				p.res.chdirDynamic = dyn
				p.idx = next
			}
		}
	} else {
		p.res.status = prefixNotGo
		return false
	}
	return true
}
