// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ownershipFile is the route census whose channel column says whether a
// route reads or mutates durable state. Its own drift test
// (cmd/eshu-local-api/cutover_ownership_test.go) locks it to the live router.
const ownershipFile = "../../../../cmd/eshu-local-api/CUTOVER_OWNERSHIP.md"

// Route channels in CUTOVER_OWNERSHIP.md.
const (
	channelRead     = "read"
	channelMutation = "mutation"
)

// specLessRoutes are the only ownership rows with no OpenAPI operation by
// design: the two browser viewers of the spec itself.
var specLessRoutes = []string{"GET /api/v0/docs", "GET /api/v0/redoc"}

// loadOwnership parses the route table into "METHOD /path" -> channel.
func loadOwnership(t *testing.T) map[string]string {
	t.Helper()
	file, err := os.Open(filepath.FromSlash(ownershipFile))
	if err != nil {
		t.Fatalf("open %s: %v", ownershipFile, err)
	}
	defer func() { _ = file.Close() }()
	out := map[string]string{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		route, channel, ok := ownershipRow(scanner.Text())
		if !ok {
			continue
		}
		if _, dup := out[route]; dup {
			t.Fatalf("%s lists %s twice", ownershipFile, route)
		}
		out[route] = channel
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", ownershipFile, err)
	}
	if len(out) == 0 {
		t.Fatalf("%s has no route rows", ownershipFile)
	}
	return out
}

// ownershipRow reads one "| `METHOD /path` | family | contract | channel |"
// row. Rows of other tables in the file do not start with a backticked
// route and are skipped.
func ownershipRow(line string) (string, string, bool) {
	if !strings.HasPrefix(line, "| `") {
		return "", "", false
	}
	cells := strings.Split(line, "|")
	if len(cells) < 5 {
		return "", "", false
	}
	route := strings.Trim(strings.TrimSpace(cells[1]), "`")
	method, _, ok := strings.Cut(route, " ")
	if !ok || strings.ToUpper(method) != method {
		return "", "", false
	}
	return route, strings.TrimSpace(cells[4]), true
}
