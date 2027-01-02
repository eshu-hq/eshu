// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"

	rolechain "github.com/eshu-hq/eshu/examples/reducers/iam-role-chain"
)

// request encodes a valid request for the pilot with the given deadline.
func request(t *testing.T, deadline time.Time) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../manifest.yaml")
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var m conformance.Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	req := reducer.Request{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		GrantID:         m.Metadata.ID + "@" + m.Metadata.Version,
		Claim: reducer.Claim{
			ComponentID: m.Metadata.ID, InstanceID: "inst-1", Domain: rolechain.ClaimDomain,
			Scope: reducer.Scope{ID: "aws:123456789012", Kind: "account"}, GenerationID: "gen-1",
			WorkItemID: "work-1", FencingToken: "fence-1", Attempt: 1, Deadline: deadline,
		},
		Quotas:   m.Quotas(),
		Contract: m.Contract(),
	}
	out, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	return out
}

// TestRunServesOneClaim proves the binary's entry point reads one request
// from stdin, writes frames ending in a terminal to stdout, and exits 0.
func TestRunServesOneClaim(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), bytes.NewReader(request(t, time.Now().Add(time.Hour))), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr %q, want 0", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"terminal"`) {
		t.Fatalf("stdout %q has no terminal frame", stdout.String())
	}
}

// TestRunFailsClosedOnBadInput proves malformed stdin exits 1 with a prefixed
// error on stderr and no frames on stdout.
func TestRunFailsClosedOnBadInput(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), strings.NewReader("{not json"), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run() = %d, want 1", code)
	}
	if !strings.HasPrefix(stderr.String(), "iam-role-chain: ") {
		t.Fatalf("stderr = %q, want an iam-role-chain: prefix", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want no frames", stdout.String())
	}
}
