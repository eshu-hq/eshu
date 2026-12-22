// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"errors"
	"strings"
	"testing"
)

type stubNVDBaselineClient struct {
	lastMethod string
	lastPath   string
	lastBody   map[string]any
	resp       any
	err        error
}

func (c *stubNVDBaselineClient) Get(path string, result any) error {
	c.lastMethod = "GET"
	c.lastPath = path
	if c.err != nil {
		return c.err
	}
	if ptr, ok := result.(*any); ok {
		*ptr = c.resp
	}
	return nil
}

func (c *stubNVDBaselineClient) Post(path string, body, result any) error {
	c.lastMethod = "POST"
	c.lastPath = path
	if m, ok := body.(map[string]any); ok {
		c.lastBody = m
	}
	if c.err != nil {
		return c.err
	}
	if ptr, ok := result.(*any); ok {
		*ptr = c.resp
	}
	return nil
}

func TestNVDBaselineCLIControlValidationAndRequests(t *testing.T) {
	t.Parallel()

	client := &stubNVDBaselineClient{resp: map[string]any{"status": "paused"}}

	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{Reason: "r", Actor: "a"}); err == nil || !strings.Contains(err.Error(), "--run-id") {
		t.Fatalf("PauseNVDBaseline missing run-id = %v, want --run-id error", err)
	}
	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: "run-1", Actor: "a"}); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatalf("PauseNVDBaseline missing reason = %v, want --reason error", err)
	}
	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: "run-1", Reason: "r"}); err == nil || !strings.Contains(err.Error(), "--actor") {
		t.Fatalf("PauseNVDBaseline missing actor = %v, want --actor error", err)
	}

	got, err := PauseNVDBaseline(client, NVDBaselineControlInput{
		BaselineRunID: "  run-1  ",
		Reason:        "  soak latency  ",
		Actor:         "  oncall-alice  ",
	})
	if err != nil {
		t.Fatalf("PauseNVDBaseline() error = %v", err)
	}
	if client.lastMethod != "POST" || client.lastPath != "/api/v0/admin/nvd-baseline/pause" {
		t.Fatalf("pause request = (%s %s)", client.lastMethod, client.lastPath)
	}
	if client.lastBody["baseline_run_id"] != "run-1" || client.lastBody["reason"] != "soak latency" || client.lastBody["actor"] != "oncall-alice" {
		t.Fatalf("pause body = %v", client.lastBody)
	}
	if got == nil {
		t.Fatal("pause response = nil")
	}

	client.resp = map[string]any{"status": "resumed"}
	if _, err := ResumeNVDBaseline(client, NVDBaselineControlInput{
		BaselineRunID: "run-1",
		Reason:        "recovered",
		Actor:         "oncall-bob",
	}); err != nil {
		t.Fatalf("ResumeNVDBaseline() error = %v", err)
	}
	if client.lastMethod != "POST" || client.lastPath != "/api/v0/admin/nvd-baseline/resume" {
		t.Fatalf("resume request = (%s %s)", client.lastMethod, client.lastPath)
	}

	if _, err := NVDBaselineStatus(client, "  "); err == nil || !strings.Contains(err.Error(), "--run-id") {
		t.Fatalf("NVDBaselineStatus missing run-id = %v", err)
	}
	client.resp = map[string]any{"state": "paused"}
	if _, err := NVDBaselineStatus(client, "run 1/a"); err != nil {
		t.Fatalf("NVDBaselineStatus() error = %v", err)
	}
	if client.lastMethod != "GET" || client.lastPath != "/api/v0/admin/nvd-baseline/status?baseline_run_id=run+1%2Fa" {
		t.Fatalf("status request = (%s %s)", client.lastMethod, client.lastPath)
	}

	wantErr := errors.New("403 forbidden")
	errClient := &stubNVDBaselineClient{err: wantErr}
	if _, err := NVDBaselineStatus(errClient, "run-1"); !errors.Is(err, wantErr) {
		t.Fatalf("status error = %v, want %v", err, wantErr)
	}
}

func TestNVDBaselineCLIControlLengthBounds(t *testing.T) {
	t.Parallel()

	at512 := strings.Repeat("x", 512)
	over512 := strings.Repeat("x", 513)
	client := &stubNVDBaselineClient{resp: map[string]any{"status": "paused"}}

	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{
		BaselineRunID: at512,
		Reason:        at512,
		Actor:         at512,
	}); err != nil {
		t.Fatalf("PauseNVDBaseline(512) error = %v, want nil", err)
	}
	if _, err := ResumeNVDBaseline(client, NVDBaselineControlInput{
		BaselineRunID: at512,
		Reason:        at512,
		Actor:         at512,
	}); err != nil {
		t.Fatalf("ResumeNVDBaseline(512) error = %v, want nil", err)
	}
	if _, err := NVDBaselineStatus(client, at512); err != nil {
		t.Fatalf("NVDBaselineStatus(512) error = %v, want nil", err)
	}

	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: over512, Reason: "r", Actor: "a"}); err == nil || !strings.Contains(err.Error(), "--run-id") {
		t.Fatalf("PauseNVDBaseline(513 run-id) = %v, want --run-id error", err)
	}
	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: "run-1", Reason: over512, Actor: "a"}); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatalf("PauseNVDBaseline(513 reason) = %v, want --reason error", err)
	}
	if _, err := PauseNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: "run-1", Reason: "r", Actor: over512}); err == nil || !strings.Contains(err.Error(), "--actor") {
		t.Fatalf("PauseNVDBaseline(513 actor) = %v, want --actor error", err)
	}
	if _, err := ResumeNVDBaseline(client, NVDBaselineControlInput{BaselineRunID: "run-1", Reason: over512, Actor: "a"}); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatalf("ResumeNVDBaseline(513 reason) = %v, want --reason error", err)
	}
	if _, err := NVDBaselineStatus(client, over512); err == nil || !strings.Contains(err.Error(), "--run-id") {
		t.Fatalf("NVDBaselineStatus(513 run-id) = %v, want --run-id error", err)
	}
}
