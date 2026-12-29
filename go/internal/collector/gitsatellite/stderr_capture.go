// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// stderrHeadBytes is the share of the stderr capture that keeps the first
	// lines (startup context). The rest is a rolling tail.
	stderrHeadBytes = 4 << 10
	// stderrPendingLineBytes caps one in-flight partial line. A longer line is
	// dropped whole rather than emitted in pieces, so no secret is sliced.
	stderrPendingLineBytes = 16 << 10
	stderrPEMBeginMarker   = "PRIVATE KEY-----"
	stderrPEMRedaction     = "<redacted-private-key>"
)

// limitedBuffer retains a bounded view of a child's stderr: a head of the
// first lines and a rolling tail of the last lines, so the failing line at the
// end of a chatty run survives. It is line oriented. Every complete line is
// redacted (including PEM state tracked across lines, even across discarded
// >16 KiB lines) before it is stored; a single already-redacted line longer
// than the tail budget is trimmed on a UTF-8 rune boundary so secrets cannot
// leak a fragment. It is safe for concurrent Write and String.
type limitedBuffer struct {
	mu      sync.Mutex
	headMax int
	tailMax int

	head      bytes.Buffer
	headFull  bool
	tail      [][]byte
	tailBytes int
	dropped   int

	pending     []byte
	skipLine    bool
	skipOverlap string
	inPEM       bool
	pendingSkip int
}

func newLimitedBuffer(max int) *limitedBuffer {
	headMax := stderrHeadBytes
	if headMax > max/2 {
		headMax = max / 2
	}
	return &limitedBuffer{headMax: headMax, tailMax: max - headMax}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rest := p
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			b.appendPending(rest)
			break
		}
		b.appendPending(rest[:i])
		b.finishLine()
		rest = rest[i+1:]
	}
	return len(p), nil
}

func (b *limitedBuffer) appendPending(chunk []byte) {
	if b.skipLine {
		b.pendingSkip += len(chunk)
		b.scanSkippedForPEM(string(chunk))
		return
	}
	if len(b.pending)+len(chunk) > stderrPendingLineBytes {
		b.dropped += len(b.pending) + len(chunk)
		b.scanSkippedForPEM(string(b.pending))
		b.scanSkippedForPEM(string(chunk))
		b.pending = b.pending[:0]
		b.skipLine = true
		return
	}
	b.pending = append(b.pending, chunk...)
}

// scanSkippedForPEM updates b.inPEM across discarded chunks of an oversized
// line so a PEM BEGIN header on a >16 KiB line still suppresses following key
// body lines fail-closed.
func (b *limitedBuffer) scanSkippedForPEM(chunk string) {
	const overlapCap = 64
	combined := b.skipOverlap + chunk
	pos := 0
	for pos < len(combined) {
		if b.inPEM {
			idx := strings.Index(combined[pos:], "-----END ")
			if idx < 0 {
				break
			}
			endIdx := strings.Index(combined[pos+idx:], stderrPEMBeginMarker)
			if endIdx < 0 {
				break
			}
			b.inPEM = false
			pos += idx + endIdx + len(stderrPEMBeginMarker)
			continue
		}
		idx := strings.Index(combined[pos:], "-----BEGIN ")
		if idx < 0 {
			break
		}
		endIdx := strings.Index(combined[pos+idx:], stderrPEMBeginMarker)
		if endIdx < 0 {
			break
		}
		b.inPEM = true
		pos += idx + endIdx + len(stderrPEMBeginMarker)
	}
	if len(combined) > overlapCap {
		b.skipOverlap = combined[len(combined)-overlapCap:]
	} else {
		b.skipOverlap = combined
	}
}

func (b *limitedBuffer) finishLine() {
	defer func() {
		b.pending = b.pending[:0]
		b.skipLine = false
		b.skipOverlap = ""
		b.pendingSkip = 0
	}()
	if b.skipLine {
		b.dropped += b.pendingSkip + 1
		return
	}
	line, keep := b.redactLine(string(b.pending))
	if !keep {
		b.dropped += len(b.pending) + 1
		return
	}
	b.store([]byte(line + "\n"))
}

// redactLine applies the single-line redactions and the cross-line PEM state.
// keep is false for lines swallowed inside a private-key block.
func (b *limitedBuffer) redactLine(line string) (string, bool) {
	if b.inPEM {
		_, after, found := strings.Cut(line, "-----END ")
		if !found || !strings.Contains(after, stderrPEMBeginMarker) {
			return "", false
		}
		b.inPEM = false
		_, line, _ = strings.Cut(after, stderrPEMBeginMarker)
		return redactStderrText(line), true
	}
	if idx := strings.Index(line, "-----BEGIN "); idx >= 0 && strings.Contains(line[idx:], stderrPEMBeginMarker) {
		rest := line[idx:]
		if !strings.Contains(rest, "-----END ") {
			b.inPEM = true
		}
	}
	return redactStderrText(line), true
}

func (b *limitedBuffer) store(line []byte) {
	if !b.headFull {
		if b.head.Len()+len(line) <= b.headMax {
			b.head.Write(line)
			return
		}
		b.headFull = true
	}
	if len(line) > b.tailMax {
		trimmed := trimToRuneStart(line[len(line)-b.tailMax:])
		b.dropped += len(line) - len(trimmed)
		line = trimmed
	}
	b.tail = append(b.tail, line)
	b.tailBytes += len(line)
	for b.tailBytes > b.tailMax && len(b.tail) > 1 {
		b.tailBytes -= len(b.tail[0])
		b.dropped += len(b.tail[0])
		b.tail = b.tail[1:]
	}
}

// String returns the head, a truncation marker when lines were dropped, and
// the tail. A still-pending partial last line is redacted and included.
func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out strings.Builder
	out.Write(b.head.Bytes())
	if b.dropped > 0 {
		fmt.Fprintf(&out, "[... stderr truncated, %d bytes dropped ...]\n", b.dropped)
	}
	for _, line := range b.tail {
		out.Write(line)
	}
	if len(b.pending) > 0 && !b.skipLine && !b.inPEM {
		out.WriteString(redactStderrText(string(b.pending)))
	}
	return out.String()
}

func trimToRuneStart(p []byte) []byte {
	for len(p) > 0 && !utf8.RuneStart(p[0]) {
		p = p[1:]
	}
	return p
}
