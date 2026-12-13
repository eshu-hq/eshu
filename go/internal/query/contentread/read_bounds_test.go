// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type boundedReadTestStore struct {
	content.FakePortContentStore
	file   *querycontract.FileContent
	entity *querycontract.EntityContent
}

func (s *boundedReadTestStore) GetFileContent(_ context.Context, _, _ string) (*querycontract.FileContent, error) {
	if s.file == nil {
		return nil, nil
	}
	cp := *s.file
	return &cp, nil
}

func (s *boundedReadTestStore) GetFileLines(_ context.Context, _, _ string, startLine, endLine int) (*querycontract.FileContent, error) {
	if s.file == nil {
		return nil, nil
	}
	cp := *s.file
	lines := splitFileLines(cp.Content)
	if startLine < 1 {
		startLine = 1
	}
	if endLine < 1 || endLine > len(lines) {
		endLine = len(lines)
	}
	if startLine > len(lines) || endLine < startLine {
		cp.Content, cp.LineCount = "", 0
		return &cp, nil
	}
	selected := lines[startLine-1 : endLine]
	cp.Content = strings.Join(selected, "\n")
	cp.LineCount = len(selected)
	return &cp, nil
}

func (s *boundedReadTestStore) GetEntityContent(_ context.Context, _ string) (*querycontract.EntityContent, error) {
	if s.entity == nil {
		return nil, nil
	}
	cp := *s.entity
	return &cp, nil
}

func TestContentHandlerReadFileBoundsAndContinuation(t *testing.T) {
	t.Parallel()

	// Normal small file preserves backward-compatible shape with no truncation fields.
	smallStore := &boundedReadTestStore{
		file: &querycontract.FileContent{
			RepoID:       "repository:r_1",
			RelativePath: "small.go",
			Content:      "package small\n",
			LineCount:    1,
		},
	}
	handler := &ContentHandler{Content: smallStore}
	rec := httptest.NewRecorder()
	handler.readFile(rec, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/read",
		bytes.NewBufferString(`{"repo_id":"repository:r_1","relative_path":"small.go"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("small status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var smallResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &smallResp); err != nil {
		t.Fatalf("unmarshal small: %v", err)
	}
	if smallResp["content"] != "package small\n" {
		t.Fatalf("small content = %#v", smallResp["content"])
	}
	if _, hasTrunc := smallResp["truncated"]; hasTrunc {
		t.Fatalf("small file unexpectedly emitted truncated: %#v", smallResp)
	}

	// Oversized file with multi-byte UTF-8 runes pages cleanly without splitting runes.
	bigContent := strings.Repeat("αβγδεζηθ", 200) // 16 bytes * 200 = 3200 bytes
	bigStore := &boundedReadTestStore{
		file: &querycontract.FileContent{
			RepoID:       "repository:r_1",
			RelativePath: "big.txt",
			Content:      bigContent,
			LineCount:    1,
		},
	}
	bigHandler := &ContentHandler{Content: bigStore}

	var reassembled strings.Builder
	offset := 0
	for steps := 0; steps < 20; steps++ {
		body := fmt.Sprintf(`{"repo_id":"repository:r_1","relative_path":"big.txt","byte_offset":%d,"max_bytes":501}`, offset)
		w := httptest.NewRecorder()
		bigHandler.readFile(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/read", bytes.NewBufferString(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("step %d status = %d, want 200; body = %s", steps, w.Code, w.Body.String())
		}
		var page map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatalf("unmarshal page %d: %v", steps, err)
		}
		chunk := page["content"].(string)
		if !utf8.ValidString(chunk) {
			t.Fatalf("step %d split UTF-8 rune", steps)
		}
		reassembled.WriteString(chunk)
		if page["truncated"] != true {
			break
		}
		nextOff, ok := page["next_byte_offset"].(float64)
		if !ok || int(nextOff) <= offset {
			t.Fatalf("step %d invalid next_byte_offset = %#v (prev %d)", steps, page["next_byte_offset"], offset)
		}
		pg, ok := page["pagination"].(map[string]any)
		if !ok || pg["has_more"] != true || pg["total_count"] != float64(len(bigContent)) {
			t.Fatalf("step %d pagination = %#v", steps, page["pagination"])
		}
		// The continuation the conformance gate aliases (byte_offset) and the
		// window size (max_bytes) must round-trip through next_args.
		nextArgs, ok := pg["next_args"].(map[string]any)
		if !ok || len(nextArgs) != 2 || nextArgs["byte_offset"] != nextOff || nextArgs["max_bytes"] != float64(501) {
			t.Fatalf("step %d next_args = %#v, want {byte_offset: %v, max_bytes: 501}", steps, pg["next_args"], nextOff)
		}
		offset = int(nextOff)
	}
	if reassembled.String() != bigContent {
		t.Fatalf("reassembled len = %d, want %d", reassembled.Len(), len(bigContent))
	}

	// Rejects invalid byte_offset and over-max max_bytes.
	for _, badBody := range []string{
		`{"repo_id":"repository:r_1","relative_path":"big.txt","byte_offset":-1}`,
		`{"repo_id":"repository:r_1","relative_path":"big.txt","max_bytes":-5}`,
		`{"repo_id":"repository:r_1","relative_path":"big.txt","max_bytes":1048577}`,
	} {
		w := httptest.NewRecorder()
		bigHandler.readFile(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/read", bytes.NewBufferString(badBody)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400; body = %s", badBody, w.Code, w.Body.String())
		}
	}
}

func TestContentHandlerReadFileLinesEnforcesMaxSpan(t *testing.T) {
	t.Parallel()

	allLines := make([]string, 650)
	for i := range allLines {
		allLines[i] = fmt.Sprintf("line-%d", i+1)
	}
	store := &boundedReadTestStore{
		file: &querycontract.FileContent{
			RepoID:       "repository:r_1",
			RelativePath: "long.go",
			Content:      strings.Join(allLines, "\n"),
			LineCount:    len(allLines),
		},
	}
	handler := &ContentHandler{Content: store}

	// Requesting 1..650 clamps to 500 lines and reports truncated + next_start_line=501.
	w := httptest.NewRecorder()
	handler.readFileLines(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/lines",
		bytes.NewBufferString(`{"repo_id":"repository:r_1","relative_path":"long.go","start_line":1,"end_line":650}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got, want := resp["line_count"], float64(ContentFileLinesMaxSpan); got != want {
		t.Fatalf("line_count = %#v, want %#v", got, want)
	}
	if got, want := resp["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want true", got)
	}
	if got, want := resp["next_start_line"], float64(ContentFileLinesMaxSpan+1); got != want {
		t.Fatalf("next_start_line = %#v, want %#v", got, want)
	}

	// Follow-up from 501..1200 hits EOF (150 lines) with truncated omitted/false.
	w2 := httptest.NewRecorder()
	handler.readFileLines(w2, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/lines",
		bytes.NewBufferString(`{"repo_id":"repository:r_1","relative_path":"long.go","start_line":501,"end_line":1200}`)))
	if w2.Code != http.StatusOK {
		t.Fatalf("status2 = %d, want 200; body = %s", w2.Code, w2.Body.String())
	}
	var resp2 map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("unmarshal2: %v", err)
	}
	if got, want := resp2["line_count"], float64(150); got != want {
		t.Fatalf("line_count2 = %#v, want 150", got)
	}
	if resp2["truncated"] == true {
		t.Fatalf("terminal slice unexpectedly truncated: %#v", resp2)
	}
}

func TestContentHandlerReadEntityCapsSourceCache(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("x", ContentEntitySourceMaxBytes+256)
	store := &boundedReadTestStore{
		entity: &querycontract.EntityContent{
			EntityID:     "content-entity:e_big",
			RepoID:       "repository:r_1",
			RelativePath: "big.go",
			EntityType:   "Function",
			EntityName:   "BigFn",
			StartLine:    1,
			EndLine:      2000,
			SourceCache:  oversized,
		},
	}
	handler := &ContentHandler{Content: store}
	w := httptest.NewRecorder()
	handler.readEntity(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/entities/read",
		bytes.NewBufferString(`{"entity_id":"content-entity:e_big"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got, want := len(resp["source_cache"].(string)), ContentEntitySourceMaxBytes; got != want {
		t.Fatalf("len(source_cache) = %d, want %d", got, want)
	}
	if got, want := resp["source_truncated"], true; got != want {
		t.Fatalf("source_truncated = %#v, want true", got)
	}
	if got, want := resp["source_total_bytes"], float64(len(oversized)); got != want {
		t.Fatalf("source_total_bytes = %#v, want %v", got, want)
	}
	if got, want := resp["source_max_bytes"], float64(ContentEntitySourceMaxBytes); got != want {
		t.Fatalf("source_max_bytes = %#v, want %v", got, want)
	}
}

func TestContentHandlerReadFileUTF8EdgeCases(t *testing.T) {
	t.Parallel()

	multiByte := "😀αβc"
	store := &boundedReadTestStore{
		file: &querycontract.FileContent{
			RepoID:       "repository:r_1",
			RelativePath: "utf8.txt",
			Content:      multiByte,
			LineCount:    1,
		},
	}
	handler := &ContentHandler{Content: store}

	// Mid-rune byte_offset (bytes 1, 2, 3 inside 4-byte emoji) must be rejected cleanly with 400.
	for _, midOffset := range []int{1, 2, 3, 5} {
		body := fmt.Sprintf(`{"repo_id":"repository:r_1","relative_path":"utf8.txt","byte_offset":%d,"max_bytes":16}`, midOffset)
		w := httptest.NewRecorder()
		handler.readFile(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/read", bytes.NewBufferString(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("mid-rune offset %d status = %d, want 400; body = %s", midOffset, w.Code, w.Body.String())
		}
	}

	// Tiny max_bytes (1, 2, 3) must extend to rune end so valid UTF-8 is never split into U+FFFD.
	for _, maxBytes := range []int{1, 2, 3} {
		var reassembled strings.Builder
		offset := 0
		for step := 0; step < 20; step++ {
			body := fmt.Sprintf(`{"repo_id":"repository:r_1","relative_path":"utf8.txt","byte_offset":%d,"max_bytes":%d}`, offset, maxBytes)
			w := httptest.NewRecorder()
			handler.readFile(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/read", bytes.NewBufferString(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("max_bytes=%d step=%d status = %d, want 200; body = %s", maxBytes, step, w.Code, w.Body.String())
			}
			var page map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			chunk := page["content"].(string)
			if !utf8.ValidString(chunk) || strings.ContainsRune(chunk, utf8.RuneError) {
				t.Fatalf("max_bytes=%d step=%d returned invalid UTF-8 chunk %q", maxBytes, step, chunk)
			}
			reassembled.WriteString(chunk)
			if page["truncated"] != true {
				break
			}
			nextOff, ok := page["next_byte_offset"].(float64)
			if !ok || int(nextOff) <= offset {
				t.Fatalf("max_bytes=%d step=%d invalid next_byte_offset=%#v (prev %d)", maxBytes, step, page["next_byte_offset"], offset)
			}
			offset = int(nextOff)
		}
		if reassembled.String() != multiByte {
			t.Fatalf("max_bytes=%d reassembled = %q, want %q", maxBytes, reassembled.String(), multiByte)
		}
	}
}

func TestContentHandlerReadFileLinesTrailingNewlineNoOffByOne(t *testing.T) {
	t.Parallel()

	// Exact 500-line file with a POSIX trailing newline must NOT report truncated.
	lines500 := make([]string, ContentFileLinesMaxSpan)
	for i := range lines500 {
		lines500[i] = fmt.Sprintf("line-%d", i+1)
	}
	store := &boundedReadTestStore{
		file: &querycontract.FileContent{
			RepoID:       "repository:r_1",
			RelativePath: "exact500.go",
			Content:      strings.Join(lines500, "\n") + "\n",
			LineCount:    ContentFileLinesMaxSpan,
		},
	}
	handler := &ContentHandler{Content: store}

	w := httptest.NewRecorder()
	handler.readFileLines(w, httptest.NewRequest(http.MethodPost, "/api/v0/content/files/lines",
		bytes.NewBufferString(`{"repo_id":"repository:r_1","relative_path":"exact500.go","start_line":1,"end_line":600}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["truncated"] == true {
		t.Fatalf("exact 500-line file with trailing newline unexpectedly truncated: %#v", resp)
	}
	if _, hasNext := resp["next_start_line"]; hasNext {
		t.Fatalf("exact 500-line file unexpectedly set next_start_line: %#v", resp["next_start_line"])
	}
	if got, want := resp["line_count"], float64(ContentFileLinesMaxSpan); got != want {
		t.Fatalf("line_count = %#v, want %#v", got, want)
	}
}
