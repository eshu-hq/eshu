// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"

	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const (
	// maxAWSTimingScanBytes bounds total stderr bytes the streaming AWS timing
	// scanner inspects per satellite invocation while the raw stderr capture
	// buffer stays capped at defaultStderrLimitBytes (64 KiB). A large
	// multi-region AWS claim emits service read lines across all services and
	// regions and prints Inspector v2 posture read lines last; 512 KiB covers
	// those lines in O(1) memory without retaining raw stderr.
	maxAWSTimingScanBytes = 512 * 1024
	// maxAWSTimingScanLines bounds total stderr lines the streaming AWS timing
	// scanner inspects per satellite invocation.
	maxAWSTimingScanLines = 2048
)

// stderrCapture tees satellite stderr into the bounded raw stderr buffer and,
// for aws claims only, into a bounded streaming AWS timing scanner. Non-aws
// claims leave awsScanner nil and pay one nil check per write with zero
// scanning or extra allocation.
type stderrCapture struct {
	buf        *sandbox.LimitedBuffer
	awsScanner *awsTimingStderrScanner
}

func newStderrCapture(collectorKind string, limit int64) *stderrCapture {
	c := &stderrCapture{
		buf: sandbox.NewLimitedBuffer(limit),
	}
	if collectorKind == string(scope.CollectorAWS) {
		c.awsScanner = newAWSTimingStderrScanner()
	}
	return c
}

func (c *stderrCapture) Write(payload []byte) (int, error) {
	n, err := c.buf.Write(payload)
	if c.awsScanner != nil {
		_, _ = c.awsScanner.Write(payload)
	}
	return n, err
}

func (c *stderrCapture) Bytes() []byte   { return c.buf.Bytes() }
func (c *stderrCapture) Len() int        { return c.buf.Len() }
func (c *stderrCapture) Truncated() bool { return c.buf.Truncated() }

func (c *stderrCapture) awsTimings() *AWSReadTimings {
	if c.awsScanner == nil {
		return nil
	}
	return c.awsScanner.Timings()
}

// awsTimingStderrScanner streams satellite stderr line-by-line in O(1) memory
// (at most one maxStderrRecordBytes line buffer plus the static service map)
// up to maxBytes and maxLines. Any byte or line past those caps flips
// truncated to true without buffering further input.
//
// Single-writer contract: awsTimingStderrScanner is not safe for concurrent
// use. A single writer feeds all stderr chunks through Write (e.g., exec.Cmd's
// stderr copy goroutine before Wait returns), and the caller invokes Timings
// only after writes have completed. Calling Timings seals the scanner as a
// terminal snapshot: subsequent Write calls return (len(p), nil) without
// mutating scanner state.
type awsTimingStderrScanner struct {
	maxBytes       int64
	maxLines       int
	bytesScanned   int64
	linesScanned   int
	truncated      bool
	finished       bool
	lineBuf        []byte
	lineOversize   bool
	serviceTotals  map[string]int64
	posture        *AWSPostureReadFigures
	droppedRecords int64
}

func newAWSTimingStderrScanner() *awsTimingStderrScanner {
	return newBoundedAWSTimingStderrScanner(maxAWSTimingScanBytes, maxAWSTimingScanLines)
}

func newBoundedAWSTimingStderrScanner(maxBytes int64, maxLines int) *awsTimingStderrScanner {
	return &awsTimingStderrScanner{
		maxBytes: maxBytes,
		maxLines: maxLines,
	}
}

// matchesAWSTimingPrefilter checks whether line contains the canonical JSON
// byte token "service read" or "posture read". Because finishLine passes
// s.lineBuf (capped at the first maxStderrRecordBytes / 4 KiB prefix of each
// line), droppedRecords counts lines whose canonical token appears within that
// first 4 KiB prefix. Production slog emits "msg" early without \u0020
// escaping; oversize lines whose token appears past 4 KiB, or lines with
// Unicode-escaped msg tokens, are not counted in droppedRecords and still fail
// closed without relaying.
func matchesAWSTimingPrefilter(line []byte) bool {
	return bytes.Contains(line, awsServiceReadToken) || bytes.Contains(line, awsPostureReadToken)
}

// Write consumes one stderr chunk, scanning complete lines up to maxBytes and
// maxLines. It never returns an error so the satellite child cannot stall on a
// broken stderr pipe. Once Timings has sealed the scanner (s.finished) or the
// scan cap has been exceeded (s.truncated), Write returns (len(p), nil)
// without mutating scanner state.
func (s *awsTimingStderrScanner) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 || s.truncated || s.finished {
		return n, nil
	}
	for len(p) > 0 {
		if s.bytesScanned >= s.maxBytes {
			s.markTruncated()
			return n, nil
		}
		if len(s.lineBuf) == 0 && !s.lineOversize && s.linesScanned >= s.maxLines {
			s.markTruncated()
			return n, nil
		}
		remaining := s.maxBytes - s.bytesScanned
		chunk := p
		hitByteCap := false
		if int64(len(chunk)) > remaining {
			chunk = chunk[:remaining]
			hitByteCap = true
		}
		if nl := bytes.IndexByte(chunk, '\n'); nl >= 0 {
			s.appendToLine(chunk[:nl])
			s.bytesScanned += int64(nl + 1)
			s.finishLine()
			p = p[nl+1:]
			continue
		}
		s.appendToLine(chunk)
		s.bytesScanned += int64(len(chunk))
		if hitByteCap {
			s.markTruncated()
			return n, nil
		}
		return n, nil
	}
	return n, nil
}

func (s *awsTimingStderrScanner) appendToLine(segment []byte) {
	if s.lineOversize || len(segment) == 0 {
		return
	}
	room := maxStderrRecordBytes - len(s.lineBuf)
	if len(segment) > room {
		s.lineBuf = append(s.lineBuf, segment[:room]...)
		s.lineOversize = true
		return
	}
	s.lineBuf = append(s.lineBuf, segment...)
}

// finishLine evaluates the buffered line (or its first maxStderrRecordBytes
// prefix when lineOversize is true). droppedRecords counts only lines whose
// canonical "service read" / "posture read" byte token appears within that
// 4 KiB prefix; oversize lines with the token past 4 KiB or Unicode-escaped
// msg tokens still fail closed without relaying.
func (s *awsTimingStderrScanner) finishLine() {
	s.linesScanned++
	if s.lineOversize {
		if matchesAWSTimingPrefilter(s.lineBuf) {
			s.droppedRecords = saturatingAddInt64(s.droppedRecords, 1)
		}
	} else if len(s.lineBuf) > 0 && matchesAWSTimingPrefilter(s.lineBuf) {
		if parsed, ok := parseAWSReadTimingLine(s.lineBuf); ok {
			s.recordParsed(parsed)
		} else {
			s.droppedRecords = saturatingAddInt64(s.droppedRecords, 1)
		}
	}
	s.lineBuf = s.lineBuf[:0]
	s.lineOversize = false
}

func (s *awsTimingStderrScanner) recordParsed(parsed parsedAWSTimingLine) {
	if parsed.isPosture {
		if s.posture == nil {
			s.posture = &AWSPostureReadFigures{}
		}
		s.posture.DurationMS = saturatingAddInt64(s.posture.DurationMS, parsed.durationMS)
		s.posture.CoveragePages = saturatingAddInt64(s.posture.CoveragePages, parsed.coveragePages)
		s.posture.FindingPages = saturatingAddInt64(s.posture.FindingPages, parsed.findingPages)
		s.posture.Rows = saturatingAddInt64(s.posture.Rows, parsed.rows)
		return
	}
	if s.serviceTotals == nil {
		s.serviceTotals = make(map[string]int64, 8)
	}
	s.serviceTotals[parsed.service] = saturatingAddInt64(s.serviceTotals[parsed.service], parsed.durationMS)
}

func (s *awsTimingStderrScanner) markTruncated() {
	s.truncated = true
	s.lineBuf = s.lineBuf[:0]
	s.lineOversize = false
}

// Timings finalizes any unterminated trailing line within the scan cap, seals
// the scanner so subsequent Write calls become no-ops (terminal snapshot), and
// returns the aggregated timings, or nil when no valid record, dropped record,
// or truncation occurred. Callers must invoke Timings only after the single
// writer has finished writing.
func (s *awsTimingStderrScanner) Timings() *AWSReadTimings {
	if !s.finished {
		s.finished = true
		if !s.truncated && (len(s.lineBuf) > 0 || s.lineOversize) {
			s.finishLine()
		}
	}
	if len(s.serviceTotals) == 0 && s.posture == nil && s.droppedRecords == 0 && !s.truncated {
		return nil
	}
	var posture *AWSPostureReadFigures
	if s.posture != nil {
		p := *s.posture
		posture = &p
	}
	return &AWSReadTimings{
		Services:       sortedAWSServiceTimings(s.serviceTotals),
		Posture:        posture,
		DroppedRecords: s.droppedRecords,
		Truncated:      s.truncated,
	}
}
