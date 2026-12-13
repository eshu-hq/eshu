// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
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
