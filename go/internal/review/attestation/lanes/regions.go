// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"fmt"
	"strings"
)

// maxRegionCells bounds the dynamic program that counts choices. A region this
// large is not a small conflict fix; the lane refuses instead of guessing.
const maxRegionCells = 4_000_000

// maxPartitionNodes bounds the search that lines a resolution up with the
// plain text around a file's conflict regions.
const maxPartitionNodes = 20_000

// conflictRegion is one conflict region of a marker file. ours is main's side
// (the first merge-tree argument); theirs is the replayed commit's side.
type conflictRegion struct {
	ours   []string
	theirs []string
}

// markerFile is a conflicted file split into plain text and regions:
// plain[0] region[0] plain[1] ... region[n-1] plain[n].
type markerFile struct {
	plain   [][]string
	regions []conflictRegion
}

// markerLike reports whether line looks like any conflict marker.
func markerLike(line string) bool {
	return line == "=======" || isMarker(line, "<<<<<<<") || isMarker(line, "|||||||") || isMarker(line, ">>>>>>>")
}

func isMarker(line, marker string) bool {
	return line == marker || strings.HasPrefix(line, marker+" ")
}

// parseMarkers splits a conflicted file. A file with no region, an
// unterminated or nested region, or a NUL byte cannot be measured.
func parseMarkers(content string) (markerFile, error) {
	if strings.IndexByte(content, 0) >= 0 {
		return markerFile{}, fmt.Errorf("binary conflict content")
	}
	var mf markerFile
	current := []string{}
	var region *conflictRegion
	section := ""
	for _, line := range strings.Split(content, "\n") {
		switch {
		case region == nil && isMarker(line, "<<<<<<<"):
			mf.plain = append(mf.plain, current)
			current = []string{}
			region, section = &conflictRegion{}, "ours"
		case region != nil && isMarker(line, "<<<<<<<"):
			return markerFile{}, fmt.Errorf("nested conflict markers")
		case region != nil && section == "ours" && isMarker(line, "|||||||"):
			section = "base"
		case region != nil && (section == "ours" || section == "base") && line == "=======":
			section = "theirs"
		case region != nil && section == "theirs" && isMarker(line, ">>>>>>>"):
			mf.regions = append(mf.regions, *region)
			region, section = nil, ""
		case markerLike(line):
			// A marker where the state machine does not expect one: a second
			// "=======" (a Markdown setext underline is one), a stray marker in
			// plain text, or an end or base marker inside a side. Taking it as
			// content could move lines between sides and hide dropped ones.
			return markerFile{}, fmt.Errorf("marker-like line %q where no marker belongs", line)
		case region != nil && section == "ours":
			region.ours = append(region.ours, line)
		case region != nil && section == "theirs":
			region.theirs = append(region.theirs, line)
		case region != nil:
			// The diff3 base section is not needed.
		default:
			current = append(current, line)
		}
	}
	if region != nil {
		return markerFile{}, fmt.Errorf("unterminated conflict region")
	}
	if len(mf.regions) == 0 {
		return markerFile{}, fmt.Errorf("no conflict region in the file (a delete, rename or mode conflict cannot be measured)")
	}
	mf.plain = append(mf.plain, current)
	return mf, nil
}

// resolutions lines the resolved file up with the marker file. Every plain
// segment must appear unchanged and in order; what lies between them is the
// resolution of one region. It returns an error when no such alignment exists,
// which is an edit outside a conflict region.
func (mf markerFile) resolutions(resolved []string) ([][]string, error) {
	last := len(mf.plain) - 1
	for i := 1; i < last; i++ {
		if len(mf.plain[i]) == 0 {
			return nil, fmt.Errorf("adjacent conflict regions cannot be aligned")
		}
	}
	if len(resolved) < len(mf.plain[0])+len(mf.plain[last]) || !hasPrefix(resolved, mf.plain[0]) {
		return nil, fmt.Errorf("the resolved file changes text outside a conflict region")
	}
	nodes := 0
	out := make([][]string, len(mf.regions))
	var place func(region, pos int) bool
	place = func(region, pos int) bool {
		nodes++
		if nodes > maxPartitionNodes {
			return false
		}
		plain := mf.plain[region+1]
		if region+1 == last {
			start := len(resolved) - len(plain)
			if start < pos || !equalLines(resolved[start:], plain) {
				return false
			}
			out[region] = resolved[pos:start]
			return true
		}
		for start := pos; start+len(plain) <= len(resolved); start++ {
			if !equalLines(resolved[start:start+len(plain)], plain) {
				continue
			}
			out[region] = resolved[pos:start]
			if place(region+1, start+len(plain)) {
				return true
			}
		}
		return false
	}
	if !place(0, len(mf.plain[0])) {
		return nil, fmt.Errorf("the resolved file changes text outside a conflict region")
	}
	return out, nil
}

func hasPrefix(lines, prefix []string) bool {
	return len(lines) >= len(prefix) && equalLines(lines[:len(prefix)], prefix)
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// choiceLines counts the choices one conflict region's resolution made
// (ruling 5.3): resolution lines that are on neither side, taken in order, plus
// lines of main's side that the resolution dropped. Keeping both sides and
// taking main's side count 0; taking the PR's side over a line main changed
// counts each dropped main line.
func choiceLines(ours, theirs, resolution []string) (int, error) {
	if len(resolution)*(len(ours)+1)*(len(theirs)+1) > maxRegionCells {
		return 0, fmt.Errorf("conflict region of %d, %d and %d lines is too large to measure", len(ours), len(theirs), len(resolution))
	}
	covered := coveredBySides(resolution, ours, theirs)
	dropped := len(ours) - lcsLength(ours, resolution)
	return len(resolution) - covered + dropped, nil
}

// coveredBySides returns the most resolution lines that can be assigned to
// ours or theirs when each side's assigned lines keep that side's order.
func coveredBySides(resolution, ours, theirs []string) int {
	rows, cols := len(ours)+1, len(theirs)+1
	state := make([][]int, rows)
	for j := range state {
		state[j] = make([]int, cols)
		for k := range state[j] {
			state[j][k] = -1
		}
	}
	state[0][0] = 0
	for _, line := range resolution {
		next := make([][]int, rows)
		for j := range next {
			next[j] = append([]int(nil), state[j]...) // the line may be new content
		}
		for j := 0; j < rows; j++ {
			for k := 0; k < cols; k++ {
				value := state[j][k]
				if value < 0 {
					continue
				}
				if at := indexFrom(ours, line, j); at >= 0 && next[at+1][k] < value+1 {
					next[at+1][k] = value + 1
				}
				if at := indexFrom(theirs, line, k); at >= 0 && next[j][at+1] < value+1 {
					next[j][at+1] = value + 1
				}
			}
		}
		state = next
	}
	best := 0
	for j := range state {
		for _, value := range state[j] {
			best = max(best, value)
		}
	}
	return best
}

func indexFrom(lines []string, want string, from int) int {
	for i := from; i < len(lines); i++ {
		if lines[i] == want {
			return i
		}
	}
	return -1
}

func lcsLength(a, b []string) int {
	prev := make([]int, len(b)+1)
	for i := range a {
		cur := make([]int, len(b)+1)
		for j := range b {
			if a[i] == b[j] {
				cur[j+1] = prev[j] + 1
			} else {
				cur[j+1] = max(prev[j+1], cur[j])
			}
		}
		prev = cur
	}
	return prev[len(b)]
}
