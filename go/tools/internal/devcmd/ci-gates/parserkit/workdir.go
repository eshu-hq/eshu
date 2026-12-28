// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import "strings"

type packageKind int

const (
	pkgOther packageKind = iota
	pkgParent
	pkgParentChild
	pkgChild
	pkgInvalid
)

type prefixStatus int

const (
	prefixOK prefixStatus = iota
	prefixNotGo
	prefixUnsupported
)

type goTestPrefixResult struct {
	status         prefixStatus
	argStart       int
	hasChdir       bool
	chdir          string
	chdirDynamic   bool
	envSplitString string
	assignDynamic  bool
	goflags        goflagsState
	wrapperCommand string
	wrapperDynamic bool
	envSplitExecGo bool
}

type goflagsState struct {
	present   bool
	value     string
	dynamic   bool
	exported  bool
	effective bool
}

func (g *goflagsState) clear() {
	*g = goflagsState{}
}

func (g *goflagsState) recordShellAssignment(assignment string, dynamic bool) {
	if strings.HasPrefix(assignment, "GOFLAGS+=") {
		g.present = true
		g.value += strings.TrimPrefix(assignment, "GOFLAGS+=")
		g.dynamic = dynamic
	} else if strings.HasPrefix(assignment, "GOFLAGS=") {
		g.present = true
		g.value = strings.TrimPrefix(assignment, "GOFLAGS=")
		g.dynamic = dynamic
	}
}

func (g *goflagsState) recordCommandAssignment(assignment string, dynamic bool) {
	g.recordShellAssignment(assignment, dynamic)
	if strings.HasPrefix(assignment, "GOFLAGS=") {
		g.effective = true
	}
}

func appendCWD(base, rel string) string {
	if rel == "" {
		return base
	}
	if base == "" {
		return rel
	}
	return strings.TrimRight(base, "/") + "/" + rel
}

func extractShellChangeDirectory(input string) (cmd, chdir string, chdirDynamic bool, ok bool) {
	if !strings.HasPrefix(input, "cd") || len(input) < 3 || !isShellSpace(input[2]) {
		return input, "", false, false
	}
	firstLine := input
	if nl := strings.IndexByte(input, '\n'); nl >= 0 {
		firstLine = input[:nl]
	}
	var shellPrefix, rest string
	if idx := strings.Index(firstLine, "&&"); idx >= 0 {
		shellPrefix = input[:idx]
		rest = input[idx+2:]
	} else if nl := strings.IndexByte(input, '\n'); nl >= 0 {
		shellPrefix = input[:nl]
		rest = input[nl+1:]
	} else {
		return input, "", false, false
	}

	toks, valid := tokenizeShellCommand(shellPrefix)
	if valid && len(toks) == 2 && toks[0].text == "cd" {
		chdir = toks[1].text
		chdirDynamic = toks[1].shellExpansion
	} else {
		chdirDynamic = true
	}

	rest = strings.TrimLeftFunc(rest, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' })
	if strings.HasPrefix(rest, "\\\r\n") {
		rest = rest[3:]
	} else if strings.HasPrefix(rest, "\\\n") {
		rest = rest[2:]
	}
	rest = strings.TrimLeft(rest, " \t\r\n")
	return rest, chdir, chdirDynamic, true
}

func normalizeRepoPath(base, p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "/") {
		return "", false
	}
	combined := strings.TrimPrefix(p, "./")
	if base != "." {
		combined = base + "/" + combined
	}
	var segs []string
	for _, comp := range strings.Split(combined, "/") {
		switch comp {
		case "", ".":
		case "..":
			if len(segs) == 0 {
				return "", false
			}
			segs = segs[:len(segs)-1]
		default:
			segs = append(segs, comp)
		}
	}
	if len(segs) == 0 {
		return ".", true
	}
	return strings.Join(segs, "/"), true
}

func changeDirectoryCandidates(chdir string, dynamic bool) ([]string, bool) {
	if dynamic {
		return nil, false
	}
	var cands []string
	for _, base := range []string{".", "go"} {
		cand, ok := normalizeRepoPath(base, chdir)
		if !ok {
			continue
		}
		dup := false
		for _, existing := range cands {
			if existing == cand {
				dup = true
				break
			}
		}
		if !dup {
			cands = append(cands, cand)
		}
	}
	return cands, len(cands) > 0
}

func normalizeRelativePackagePath(p string) (string, bool) {
	if !strings.HasPrefix(p, "./") {
		return "", false
	}
	rest := strings.TrimPrefix(p, "./")
	var segs []string
	for _, comp := range strings.Split(rest, "/") {
		switch comp {
		case "", ".":
		case "..":
			if len(segs) == 0 {
				return "", false
			}
			segs = segs[:len(segs)-1]
		default:
			segs = append(segs, comp)
		}
	}
	if len(segs) == 0 {
		return ".", true
	}
	return "./" + strings.Join(segs, "/"), true
}

func isParentParserPackage(p string) bool {
	if p == "internal/parser" || p == "github.com/eshu-hq/eshu/go/internal/parser" {
		return true
	}
	norm, ok := normalizeRelativePackagePath(p)
	return ok && norm == "./internal/parser"
}

func isRustParserPackage(p string) bool {
	if p == "github.com/eshu-hq/eshu/go/internal/parser/rust" || p == "github.com/eshu-hq/eshu/go/internal/parser/rust/..." {
		return true
	}
	norm, ok := normalizeRelativePackagePath(p)
	return ok && (norm == "./internal/parser/rust" || norm == "./internal/parser/rust/...")
}

func isRecursiveParentParserPackage(p string) bool {
	if p == "github.com/eshu-hq/eshu/go/internal/parser/..." {
		return true
	}
	norm, ok := normalizeRelativePackagePath(p)
	return ok && norm == "./internal/parser/..."
}

func isAmbiguousRelativeParserPackage(p string) bool {
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return true
	}
	switch p {
	case "./parser", "./parser/...", "./parser/rust", "./parser/rust/...", "./rust", "./rust/...":
		return true
	}
	return false
}

func classifyPackageFromDirectory(dir, pkg string) packageKind {
	switch pkg {
	case "github.com/eshu-hq/eshu/go/internal/parser":
		return pkgParent
	case "github.com/eshu-hq/eshu/go/internal/parser/...":
		return pkgParentChild
	case "github.com/eshu-hq/eshu/go/internal/parser/rust", "github.com/eshu-hq/eshu/go/internal/parser/rust/...":
		return pkgChild
	}
	if pkg != "." && pkg != ".." && !strings.HasPrefix(pkg, "./") && !strings.HasPrefix(pkg, "../") {
		return pkgOther
	}
	resolved, ok := normalizeRepoPath(dir, pkg)
	if !ok {
		return pkgInvalid
	}
	switch resolved {
	case "go/internal/parser":
		return pkgParent
	case "go/internal/parser/...":
		return pkgParentChild
	case "go/internal/parser/rust", "go/internal/parser/rust/...":
		return pkgChild
	default:
		return pkgOther
	}
}
