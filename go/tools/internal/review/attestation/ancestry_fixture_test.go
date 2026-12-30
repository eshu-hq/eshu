// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// ancestryCase is one block of testdata/ancestry-fixtures.tsv.
type ancestryCase struct {
	name   string
	expect string
	start  int
	force  bool
	lookup map[int]string
	lstart map[int]string
}

func loadAncestryCases(t *testing.T) []ancestryCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/ancestry-fixtures.tsv")
	if err != nil {
		t.Fatalf("read the ancestry fixtures: %v", err)
	}
	var cases []ancestryCase
	var cur *ancestryCase
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		switch f[0] {
		case "case":
			cur = &ancestryCase{name: f[1], lookup: map[int]string{}, lstart: map[int]string{}}
		case "expect":
			cur.expect = f[1]
		case "start":
			cur.start, _ = strconv.Atoi(f[1])
		case "force":
			cur.force = true
		case "ps":
			pid, _ := strconv.Atoi(f[1])
			cur.lookup[pid], cur.lstart[pid] = f[2], f[3]
		case "end":
			cases = append(cases, *cur)
			cur = nil
		default:
			t.Fatalf("unknown fixture row %q", line)
		}
	}
	if len(cases) < 30 {
		t.Fatalf("only %d ancestry fixtures", len(cases))
	}
	return cases
}

// fixtureTable answers from the raw ps text of one fixture, through the same
// parsers SystemProcessTable uses.
type fixtureTable ancestryCase

func (f fixtureTable) Lookup(pid int) (int, string, error) {
	raw, ok := f.lookup[pid]
	if !ok || raw == "@fail" {
		return 0, "", fmt.Errorf("ps failed for pid %d", pid)
	}
	return parsePSLine(raw)
}

func (f fixtureTable) StartTime(pid int) (string, error) {
	raw, ok := f.lstart[pid]
	if !ok || raw == "@fail" {
		return "", fmt.Errorf("ps failed for pid %d", pid)
	}
	return parseStartTime(raw, pid)
}

// TestClassifyMatchesTheAncestryFixtures runs the table the shell fallback
// also runs (scripts/tests/test-review-attest-fallback.sh). The two walks must agree
// on every row.
func TestClassifyMatchesTheAncestryFixtures(t *testing.T) {
	t.Parallel()
	for _, tc := range loadAncestryCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(k string) string {
				if tc.force && k == ForceAgentEnv {
					return ForceAgentValue
				}
				return ""
			}
			c, err := Classify(fixtureTable(tc), getenv, tc.start)
			got := "error"
			switch {
			case err != nil:
			case c.Class == ClassHuman:
				got = "human"
			default:
				got = "agent:" + strings.TrimPrefix(c.Signal, "ancestor:")
			}
			if got != tc.expect {
				t.Fatalf("Classify = %q (err %v), want %q", got, err, tc.expect)
			}
		})
	}
}

// The basename list has one source: agent-executables.txt. classify.go embeds it
// and the shell fallback reads it, so a literal list in Go would let the two
// walks drift.
func TestAgentExecutablesComeOnlyFromTheEmbeddedFile(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("agent-executables.txt")
	if err != nil {
		t.Fatalf("read the list: %v", err)
	}
	var want []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			want = append(want, line)
		}
	}
	if len(want) < 7 {
		t.Fatalf("the list holds %d names", len(want))
	}
	if got := AgentExecutables(); !reflect.DeepEqual(got, want) {
		t.Fatalf("AgentExecutables = %q, want the file's %q", got, want)
	}
	source, err := os.ReadFile("classify.go")
	if err != nil {
		t.Fatalf("read classify.go: %v", err)
	}
	for _, name := range want {
		if strings.Contains(string(source), `"`+name+`"`) {
			t.Errorf("classify.go holds the literal %q; the list belongs in agent-executables.txt only", name)
		}
	}
}
