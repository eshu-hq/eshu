// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command go-mutate enumerates and applies single-site AST mutations for
// scripts/verify-go-mutation.sh (#12386).
//
// Usage:
//
//	go-mutate -mode sites -file f.go [-lines 12,14-20]
//	go-mutate -mode apply -file f.go -site 12:8:cond [-out f.go]
//
// In sites mode every mutation site whose line intersects -lines prints as
// "file:line:col:OP: desc", one per line; an empty -lines lists every site
// in the file. In apply mode the addressed site is rewritten and the
// formatted file is written to -out (default stdout).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/tools/go-mutate/mutate"
)

// resolveOutPath normalizes an -out flag value and pins the write to an
// already-existing directory: traversal sequences resolve deterministically
// through filepath.Clean, and a missing (or non-directory) parent is a
// wrapped error instead of a write through an unintended location. The flag
// itself stays operator-controlled on purpose: the verifier points it at a
// mktemp dir outside the repo while documented CLI use writes next to the
// source, so no fixed containment root can cover both legitimate targets.
func resolveOutPath(out string) (string, error) {
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("empty -out path")
	}
	abs, err := filepath.Abs(filepath.Clean(out))
	if err != nil {
		return "", fmt.Errorf("resolve -out %q: %w", out, err)
	}
	st, err := os.Stat(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("resolve -out %q: parent unavailable: %w", out, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("resolve -out %q: parent is not a directory", out)
	}
	return abs, nil
}

// parseLines parses "12,14-20" into a 1-based changed-line set.
// An empty spec returns nil, which disables line filtering.
func parseLines(spec string) (map[int]bool, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	set := map[int]bool{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			l, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return nil, fmt.Errorf("bad range %q: %w", part, err)
			}
			h, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return nil, fmt.Errorf("bad range %q: %w", part, err)
			}
			if l < 1 || h < l {
				return nil, fmt.Errorf("bad range %q", part)
			}
			for i := l; i <= h; i++ {
				set[i] = true
			}
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("bad line %q", part)
		}
		set[n] = true
	}
	return set, nil
}

func run() error {
	mode := flag.String("mode", "sites", "sites or apply")
	file := flag.String("file", "", "Go source file to read")
	lines := flag.String("lines", "", "changed lines, e.g. 12,14-20 (sites mode)")
	site := flag.String("site", "", "site ID for apply mode")
	out := flag.String("out", "", "output file for apply mode (default stdout)")
	flag.Parse()
	if *file == "" {
		return fmt.Errorf("-file is required")
	}
	src, err := os.ReadFile(*file)
	if err != nil {
		return fmt.Errorf("read %s: %w", *file, err)
	}
	switch *mode {
	case "sites":
		changed, err := parseLines(*lines)
		if err != nil {
			return err
		}
		sites, err := mutate.Sites(*file, src, changed)
		if err != nil {
			return fmt.Errorf("sites %s: %w", *file, err)
		}
		for _, s := range sites {
			fmt.Printf("%s:%s: %s\n", s.File, s.ID(), s.Desc)
		}
		return nil
	case "apply":
		if *site == "" {
			return fmt.Errorf("-site is required in apply mode")
		}
		got, err := mutate.Apply(*file, src, *site)
		if err != nil {
			return fmt.Errorf("apply %s %s: %w", *file, *site, err)
		}
		if *out == "" {
			if _, err := os.Stdout.Write(got); err != nil {
				return fmt.Errorf("write stdout: %w", err)
			}
			return nil
		}
		path, err := resolveOutPath(*out)
		if err != nil {
			return err
		}
		// #nosec G703 -- -out is the operator's own flag (same trust domain as
		// the unflagged -file input): the tool runs with the operator's uid and
		// writes where the operator said. resolveOutPath above already
		// normalizes the path and pins the write to an existing directory, and
		// no fixed containment root can cover both legitimate targets (the
		// verifier's mktemp dir outside the repo and documented in-place use).
		if err := os.WriteFile(path, got, 0o600); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		return nil
	default:
		return fmt.Errorf("unknown -mode %q: want sites or apply", *mode)
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "go-mutate: %v\n", err)
		os.Exit(1)
	}
}
