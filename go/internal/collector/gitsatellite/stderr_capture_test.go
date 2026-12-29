// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeChunked feeds s into w in fixed-size chunks so tests can place secrets
// across Write boundaries the way a real pipe splits them.
func writeChunked(t *testing.T, w *limitedBuffer, s string, chunk int) {
	t.Helper()
	for i := 0; i < len(s); i += chunk {
		end := i + chunk
		if end > len(s) {
			end = len(s)
		}
		if n, err := w.Write([]byte(s[i:end])); err != nil || n != end-i {
			t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, end-i)
		}
	}
}

func TestLimitedBufferKeepsTailErrorAfterLongInfoPrefix(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	for b.Len() < 30<<10 {
		fmt.Fprintf(&b, "INFO scanning repository path=src/pkg%06d/file.go\n", b.Len())
	}
	b.WriteString("ERROR stream handler failed: parser crashed on vendor/x.go\n")

	buf := newLimitedBuffer(maxStderrCaptureBytes)
	writeChunked(t, buf, b.String(), 997)

	captured := buf.String()
	if len(captured) > maxStderrCaptureBytes+64 {
		t.Fatalf("captured %d bytes, want <= cap %d plus marker", len(captured), maxStderrCaptureBytes)
	}
	if !strings.Contains(captured, "stream handler failed") {
		t.Fatalf("tail error line lost from capture: %q", captured[len(captured)-200:])
	}
	if !strings.HasPrefix(captured, "INFO scanning repository path=src/pkg000000") {
		t.Fatalf("head line lost from capture: %q", captured[:80])
	}
	got := SanitizeStderr(captured, 1024)
	if !strings.Contains(got, "stream handler failed") {
		t.Fatalf("SanitizeStderr dropped the tail error: %q", got)
	}
	if !strings.Contains(got, "bytes truncated") {
		t.Fatalf("SanitizeStderr output has no truncation marker: %q", got)
	}
}

func TestLimitedBufferTailStartsAtLineBoundary(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	for i := 0; b.Len() < 40<<10; i++ {
		fmt.Fprintf(&b, "LINE-%08d-END\n", i)
	}
	buf := newLimitedBuffer(maxStderrCaptureBytes)
	writeChunked(t, buf, b.String(), 513)

	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.Contains(line, "truncated") {
			continue
		}
		if !strings.HasPrefix(line, "LINE-") || !strings.HasSuffix(line, "-END") {
			t.Fatalf("captured a partial line %q", line)
		}
	}
}

func TestLimitedBufferRedactsTokenStraddlingDiscardBoundary(t *testing.T) {
	t.Parallel()

	const token = "ghp_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	head := strings.Repeat("h", stderrHeadBytes-10) + "\n"
	line := "auth failed with " + token + " for remote\n"
	middle := strings.Repeat("INFO filler line to be discarded\n", 800)
	tail := "ERROR stream handler failed\n"
	for _, chunk := range []int{1, 3, 7, 64, 4096} {
		buf := newLimitedBuffer(maxStderrCaptureBytes)
		writeChunked(t, buf, head+line+middle+tail, chunk)
		got := SanitizeStderr(buf.String(), 1024)
		assertNoFragments(t, got, token)
		if !strings.Contains(got, "stream handler failed") {
			t.Fatalf("chunk=%d: tail error lost: %q", chunk, got)
		}
	}
}

func TestLimitedBufferRedactsPEMStraddlingDiscardBoundary(t *testing.T) {
	t.Parallel()

	body := make([]string, 0, 400)
	for i := 0; i < 400; i++ {
		body = append(body, fmt.Sprintf("MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC%04dxxxxxxxxxxxxxxxxxxxx", i))
	}
	pem := "-----BEGIN PRIVATE KEY-----\n" + strings.Join(body, "\n") + "\n-----END PRIVATE KEY-----\n"
	raw := strings.Repeat("INFO startup\n", 250) + pem + "ERROR stream handler failed\n"
	for _, chunk := range []int{1, 5, 61, 1000} {
		buf := newLimitedBuffer(maxStderrCaptureBytes)
		writeChunked(t, buf, raw, chunk)
		got := SanitizeStderr(buf.String(), 1024)
		for _, frag := range []string{"MIIEvQIBADAN", "BEGIN PRIVATE", "xxxxxxxxxxxxxxxx", "END PRIVATE"} {
			if strings.Contains(got, frag) {
				t.Fatalf("chunk=%d: PEM fragment %q leaked: %q", chunk, frag, got)
			}
		}
		if !strings.Contains(got, "stream handler failed") {
			t.Fatalf("chunk=%d: tail error lost: %q", chunk, got)
		}
	}
}

func TestSanitizeStderrRedactsBeforeTruncatingAtSeam(t *testing.T) {
	t.Parallel()

	const token = "glpat-AbCdEfGhIjKlMnOpQrSt"
	const maxLen = 300
	for offset := 40; offset < 340; offset++ {
		raw := strings.Repeat("a", offset) + " " + token + " " + strings.Repeat("b", 600) + " ERROR tail marker"
		got := SanitizeStderr(raw, maxLen)
		assertNoFragments(t, got, token)
		if !strings.Contains(got, "tail marker") {
			t.Fatalf("offset=%d: tail lost: %q", offset, got)
		}
	}

	pemRaw := strings.Repeat("a", 90) + "\n-----BEGIN RSA PRIVATE KEY-----\n" +
		strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=\n", 40) +
		"-----END RSA PRIVATE KEY-----\nERROR tail marker"
	got := SanitizeStderr(pemRaw, maxLen)
	for _, frag := range []string{"QUJDREVG", "BEGIN RSA", "END RSA"} {
		if strings.Contains(got, frag) {
			t.Fatalf("PEM fragment %q leaked: %q", frag, got)
		}
	}
	if !strings.Contains(got, "tail marker") {
		t.Fatalf("tail lost after PEM redaction: %q", got)
	}
}

func TestSanitizeStderrShortInputUnchanged(t *testing.T) {
	t.Parallel()

	const raw = "fatal: repository not found"
	if got := SanitizeStderr("  "+raw+"\n", 1024); got != raw {
		t.Fatalf("SanitizeStderr() = %q, want %q", got, raw)
	}
	if got := SanitizeStderr("", 1024); got != "" {
		t.Fatalf("SanitizeStderr(empty) = %q, want empty", got)
	}
}

func TestSanitizeStderrKeepsTailLargerThanHead(t *testing.T) {
	t.Parallel()

	raw := strings.Repeat("H", 2000) + strings.Repeat("T", 2000)
	got := SanitizeStderr(raw, 900)
	head := strings.Count(got, "H")
	tail := strings.Count(got, "T")
	if tail <= head || head == 0 {
		t.Fatalf("head=%d tail=%d, want 0 < head < tail: %q", head, tail, got)
	}
	if head+tail != 900 {
		t.Fatalf("kept %d content bytes, want 900", head+tail)
	}
	if !strings.Contains(got, "[3100 bytes truncated]") {
		t.Fatalf("marker missing exact dropped count: %q", got)
	}
}

func TestSanitizeStderrNeverSplitsRunes(t *testing.T) {
	t.Parallel()

	raw := strings.Repeat("日本語エラー🙂", 400)
	for maxLen := 20; maxLen < 200; maxLen++ {
		got := SanitizeStderr(raw, maxLen)
		if !utf8.ValidString(got) {
			t.Fatalf("maxLen=%d: invalid UTF-8 in %q", maxLen, got)
		}
	}
	buf := newLimitedBuffer(maxStderrCaptureBytes)
	writeChunked(t, buf, strings.Repeat("日本語エラー🙂\n", 3000), 5)
	if got := buf.String(); !utf8.ValidString(got) {
		t.Fatalf("captured buffer holds invalid UTF-8: %q", got[:60])
	}
}

func TestLimitedBufferRedactsPEMBodyAfterOversizedBeginLine(t *testing.T) {
	t.Parallel()

	buf := newLimitedBuffer(maxStderrCaptureBytes)
	oversizedBegin := strings.Repeat("x", stderrPendingLineBytes+100) + "-----BEGIN RSA PRIVATE KEY-----\n"
	keyBody := "MIIEpAIBAAKCAQEAsupersecretkeymaterial9876543210\n"
	endLine := "-----END RSA PRIVATE KEY-----\nERROR fatal after oversized pem\n"
	writeChunked(t, buf, oversizedBegin+keyBody+endLine, 257)

	got := buf.String()
	for _, leak := range []string{"MIIEpAIBAAKCAQEA", "supersecretkeymaterial", "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(got, leak) {
			t.Fatalf("PEM leak %q survived oversized BEGIN line: %q", leak, got)
		}
	}
	if !strings.Contains(got, "ERROR fatal after oversized pem") {
		t.Fatalf("tail error line missing after oversized PEM block: %q", got)
	}
}

// assertNoFragments fails when got holds any 6-byte window of secret, which
// would mean a slice of it escaped redaction.
func assertNoFragments(t *testing.T, got, secret string) {
	t.Helper()
	const window = 6
	for i := 0; i+window <= len(secret); i++ {
		if strings.Contains(got, secret[i:i+window]) {
			t.Fatalf("secret fragment %q leaked in %q", secret[i:i+window], got)
		}
	}
}
