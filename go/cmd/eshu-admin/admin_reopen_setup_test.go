// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAdminReopenSetupFailsClosedWithoutEnvAndConfirm(t *testing.T) {
	cases := []struct {
		name       string
		envVal     string
		args       []string
		wantSubstr string
	}{
		{
			name:       "env unset and no confirm",
			envVal:     "",
			args:       []string{},
			wantSubstr: "ESHU_AUTH_SETUP_REOPEN=true",
		},
		{
			name:       "env false with confirm",
			envVal:     "false",
			args:       []string{"--confirm"},
			wantSubstr: "ESHU_AUTH_SETUP_REOPEN=true",
		},
		{
			name:       "env 1 rejected strictly",
			envVal:     "1",
			args:       []string{"--confirm"},
			wantSubstr: "ESHU_AUTH_SETUP_REOPEN=true",
		},
		{
			name:       "env true without confirm",
			envVal:     "true",
			args:       []string{},
			wantSubstr: "--confirm",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(adminSetupReopenEnv, tc.envVal)
			t.Setenv(adminCredentialDSNEnv, "")
			cmd := newAdminReopenSetupCmd()
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil {
				t.Fatal("Execute() = nil, want fail-closed error")
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestAdminReopenSetupEmitsSetupWizardGuidanceAndLoginWarning(t *testing.T) {
	t.Setenv(adminSetupReopenEnv, "true")
	var gotAllow, gotConfirm bool
	cmd := newAdminReopenSetupCmdWithRunner(func(_ context.Context, allowReopen, confirm bool) error {
		gotAllow = allowReopen
		gotConfirm = confirm
		return nil
	})
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--confirm"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !gotAllow || !gotConfirm {
		t.Fatalf("runner args = (allow=%t, confirm=%t), want (true, true)", gotAllow, gotConfirm)
	}

	requiredSnippets := []string{
		"eshu admin reset-initial-credential --username <current-username>",
		"/setup",
		"do NOT sign in via /login",
		"consumes and re-seals",
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(stdout.String(), snippet) {
			t.Errorf("stdout = %q, want guidance snippet %q", stdout.String(), snippet)
		}
		if !strings.Contains(cmd.Long, snippet) {
			t.Errorf("cmd.Long = %q, want guidance snippet %q", cmd.Long, snippet)
		}
	}
	if !strings.Contains(stdout.String(), "first-run setup reopened (audited as setup_reopened)") {
		t.Errorf("stdout = %q, want reopen confirmation", stdout.String())
	}
}
