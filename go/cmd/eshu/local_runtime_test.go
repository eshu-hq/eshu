// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
)

func TestDefaultRunLocalMCPMissingBinaryReturnsActionableError(t *testing.T) {
	t.Setenv("ESHU_MCP_BIN", "")
	t.Setenv("PATH", t.TempDir())

	cmd := &cobra.Command{}
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	})
	if err == nil {
		t.Fatal("defaultRunLocalMCP() with missing eshu-mcp succeeded, want error")
	}
	if !errors.Is(err, ErrLocalMCPBinaryNotFound) {
		t.Fatalf("missing binary error = %v, want ErrLocalMCPBinaryNotFound", err)
	}
	if !strings.Contains(err.Error(), "eshu-mcp") || !strings.Contains(err.Error(), "ESHU_MCP_BIN") {
		t.Fatalf("missing binary error = %q, want remediation naming eshu-mcp and ESHU_MCP_BIN", err.Error())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty stdout on error", out.String())
	}
}

func TestDefaultRunLocalMCPInvalidOverrideBinaryFailsClosed(t *testing.T) {
	t.Setenv("ESHU_MCP_BIN", filepath.Join(t.TempDir(), "does-not-exist"))

	cmd := &cobra.Command{}
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	})
	if err == nil {
		t.Fatal("defaultRunLocalMCP() with nonexistent ESHU_MCP_BIN succeeded, want error")
	}
	if !errors.Is(err, ErrLocalMCPBinaryNotFound) {
		t.Fatalf("invalid override error = %v, want ErrLocalMCPBinaryNotFound", err)
	}
	if !strings.Contains(err.Error(), "ESHU_MCP_BIN") {
		t.Fatalf("invalid override error = %q, want ESHU_MCP_BIN reference", err.Error())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty stdout on error", out.String())
	}
}

func TestLocalMCPExitErrorNormalizesNonPositiveCodes(t *testing.T) {
	tests := []struct {
		name string
		code int
		want int
	}{
		{name: "negative one", code: -1, want: 1},
		{name: "negative arbitrary", code: -42, want: 1},
		{name: "zero", code: 0, want: 1},
		{name: "standard failure", code: 2, want: 2},
		{name: "sigterm shell convention", code: 143, want: 143},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := &localMCPExitError{code: tc.code, message: "child failed"}
			if got := err.ExitCode(); got != tc.want {
				t.Errorf("localMCPExitError{code: %d}.ExitCode() = %d, want %d", tc.code, got, tc.want)
			}
		})
	}
}

func TestDefaultRunLocalMCPForwardsSIGTERMOnContextCancel(t *testing.T) {
	tmpDir := t.TempDir()
	readyFile := filepath.Join(tmpDir, "ready")
	pidFile := filepath.Join(tmpDir, "pid")
	sigFile := filepath.Join(tmpDir, "sig")

	fakeBin := writeFakeMCPBinary(t, `#!/usr/bin/env sh
set -eu
printf '%s\n' "$$" > "$TEST_PID_FILE"
sleep_pid=""
on_term() {
	printf 'got-sigterm\n' > "$TEST_SIG_FILE"
	if [ -n "$sleep_pid" ]; then
		kill "$sleep_pid" 2>/dev/null || true
	fi
	exit 0
}
trap on_term TERM
printf 'ready\n' > "$TEST_READY_FILE"
sleep 60 &
sleep_pid=$!
wait "$sleep_pid"
`)

	t.Setenv("ESHU_MCP_BIN", fakeBin)
	t.Setenv("TEST_READY_FILE", readyFile)
	t.Setenv("TEST_PID_FILE", pidFile)
	t.Setenv("TEST_SIG_FILE", sigFile)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := &cobra.Command{}
	cmd.SetContext(ctx)
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	done := make(chan error, 1)
	go func() {
		done <- defaultRunLocalMCP(cmd, localMCPOptions{
			Worktree:  tmpDir,
			Surface:   SurfaceCoreRouter,
			Shape:     resultshape.Structured,
			Compact:   true,
			AutoIndex: true,
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("timed out waiting for fake eshu-mcp readiness file %s", readyFile)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("defaultRunLocalMCP() after context cancel returned nil, want cancellation error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("defaultRunLocalMCP() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("defaultRunLocalMCP() did not exit after context cancellation")
	}

	rawSig, err := os.ReadFile(sigFile)
	if err != nil {
		t.Fatalf("read signal marker %s: %v (child did not receive SIGTERM before termination)", sigFile, err)
	}
	if strings.TrimSpace(string(rawSig)) != "got-sigterm" {
		t.Errorf("signal marker = %q, want got-sigterm", strings.TrimSpace(string(rawSig)))
	}

	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read child pid %s: %v", pidFile, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil {
		t.Fatalf("parse child pid %q: %v", string(rawPID), err)
	}
	if killErr := syscall.Kill(pid, 0); !errors.Is(killErr, syscall.ESRCH) {
		t.Errorf("child pid %d still alive after shutdown (kill 0 err = %v)", pid, killErr)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty stdout on cancellation", out.String())
	}
}

func TestDefaultRunLocalMCPSignalKilledChildReportsTruthfulExitCode(t *testing.T) {
	tests := []struct {
		name     string
		killArg  string
		wantSig  syscall.Signal
		wantCode int
	}{
		{
			name:     "SIGKILL",
			killArg:  "KILL",
			wantSig:  syscall.SIGKILL,
			wantCode: 128 + int(syscall.SIGKILL),
		},
		{
			name:     "SIGTERM",
			killArg:  "TERM",
			wantSig:  syscall.SIGTERM,
			wantCode: 128 + int(syscall.SIGTERM),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fakeBin := writeFakeMCPBinary(t, "#!/usr/bin/env sh\nkill -"+tc.killArg+" $$\n")
			t.Setenv("ESHU_MCP_BIN", fakeBin)

			cmd := &cobra.Command{}
			var out, errBuf bytes.Buffer
			cmd.SetIn(strings.NewReader(""))
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)

			err := defaultRunLocalMCP(cmd, localMCPOptions{
				Worktree:  t.TempDir(),
				Surface:   SurfaceCoreRouter,
				Shape:     resultshape.Structured,
				Compact:   true,
				AutoIndex: true,
			})
			if err == nil {
				t.Fatalf("defaultRunLocalMCP() succeeded when child died from %s, want error", tc.name)
			}
			var coded interface{ ExitCode() int }
			if !errors.As(err, &coded) {
				t.Fatalf("error %T (%v) does not implement ExitCode()", err, err)
			}
			if got := coded.ExitCode(); got != tc.wantCode {
				t.Errorf("ExitCode() = %d, want %d (128+%d)", got, tc.wantCode, int(tc.wantSig))
			}
			if !strings.Contains(strings.ToLower(err.Error()), "signal") || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSig.String())) {
				t.Errorf("error = %q, want message naming signal %q", err.Error(), tc.wantSig.String())
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want empty stdout on signal termination", out.String())
			}
		})
	}
}

func TestResolveLocalMCPBinaryFallbackToEshuMCPServer(t *testing.T) {
	t.Run("falls back to eshu-mcp-server when eshu-mcp absent", func(t *testing.T) {
		binDir := t.TempDir()
		fallbackPath := filepath.Join(binDir, "eshu-mcp-server")
		if err := os.WriteFile(fallbackPath, []byte("#!/bin/sh\nwhile IFS= read -r line; do printf '%s\\n' \"$line\"; done\n"), 0o755); err != nil {
			t.Fatalf("write fake eshu-mcp-server: %v", err)
		}

		t.Setenv("ESHU_MCP_BIN", "")
		t.Setenv("PATH", binDir)

		got, err := resolveLocalMCPBinary()
		if err != nil {
			t.Fatalf("resolveLocalMCPBinary() error = %v, want %s", err, fallbackPath)
		}
		if got != fallbackPath {
			t.Errorf("resolveLocalMCPBinary() = %q, want %q", got, fallbackPath)
		}

		cmd := &cobra.Command{}
		var out, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"ping\"}\n"))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)

		if err := defaultRunLocalMCP(cmd, localMCPOptions{
			Worktree:  t.TempDir(),
			Surface:   SurfaceCoreRouter,
			Shape:     resultshape.Structured,
			Compact:   true,
			AutoIndex: true,
		}); err != nil {
			t.Fatalf("defaultRunLocalMCP() via eshu-mcp-server fallback error = %v", err)
		}
		if out.String() != "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"ping\"}\n" {
			t.Errorf("stdout = %q, want echoed frame", out.String())
		}
	})

	t.Run("prefers eshu-mcp over eshu-mcp-server when both exist", func(t *testing.T) {
		binDir := t.TempDir()
		primaryPath := filepath.Join(binDir, "eshu-mcp")
		fallbackPath := filepath.Join(binDir, "eshu-mcp-server")
		if err := os.WriteFile(primaryPath, []byte("#!/usr/bin/env sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write fake eshu-mcp: %v", err)
		}
		if err := os.WriteFile(fallbackPath, []byte("#!/usr/bin/env sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write fake eshu-mcp-server: %v", err)
		}

		t.Setenv("ESHU_MCP_BIN", "")
		t.Setenv("PATH", binDir)

		got, err := resolveLocalMCPBinary()
		if err != nil {
			t.Fatalf("resolveLocalMCPBinary() error = %v", err)
		}
		if got != primaryPath {
			t.Errorf("resolveLocalMCPBinary() = %q, want primary %q", got, primaryPath)
		}
	})
}

func TestLocalMCPRejectedLocalSQLite(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   bool
	}{
		{
			name:   "stdlib flag provided but not defined",
			stderr: "flag provided but not defined: -local-sqlite\n",
			want:   true,
		},
		{
			name:   "pflag unknown flag",
			stderr: "Error: unknown flag: --local-sqlite\n",
			want:   true,
		},
		{
			name:   "unknown shorthand flag mentioning local-sqlite",
			stderr: "unknown shorthand flag: 'l' in --local-sqlite\n",
			want:   true,
		},
		{
			name:   "pre-local-sqlite fallthrough postgres pool config",
			stderr: "load postgres pool config: failed to open pool\n",
			want:   true,
		},
		{
			name:   "pre-local-sqlite fallthrough set ESHU_FACT_STORE_DSN",
			stderr: "startup failed: set ESHU_FACT_STORE_DSN\n",
			want:   true,
		},
		{
			name:   "pre-local-sqlite fallthrough ESHU_POSTGRES_DSN",
			stderr: "startup failed: ESHU_POSTGRES_DSN must be set\n",
			want:   true,
		},
		{
			name:   "hosted-only core-base-url required",
			stderr: "invalid config: --core-base-url is required\n",
			want:   true,
		},
		{
			name:   "empty stderr",
			stderr: "",
			want:   false,
		},
		{
			name:   "sqlite busy error",
			stderr: "open local sqlite graph: SQLITE_BUSY: database is locked\n",
			want:   false,
		},
		{
			name:   "supporting binary config warning mentioning bare env var",
			stderr: "local-sqlite config error: unexpected ESHU_FACT_STORE_DSN override in env\n",
			want:   false,
		},
		{
			name:   "supporting binary error mentioning bare core-base-url without startup requirement",
			stderr: "invalid flag value for core-base-url: malformed URL\n",
			want:   false,
		},
		{
			name:   "generic exit error",
			stderr: "fatal: unexpected EOF on stdio transport\n",
			want:   false,
		},
		{
			name:   "unrelated unknown flag",
			stderr: "unknown flag: --bogus\n",
			want:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := localMCPRejectedLocalSQLite(tc.stderr); got != tc.want {
				t.Errorf("localMCPRejectedLocalSQLite(%q) = %t, want %t", tc.stderr, got, tc.want)
			}
		})
	}
}

func TestDefaultRunLocalMCPPreLocalSQLitePostgresFallthroughReturnsUpgradeGuidance(t *testing.T) {
	fakeBin := writeFakeMCPBinary(t, `#!/usr/bin/env sh
echo "load postgres pool config: set ESHU_FACT_STORE_DSN" >&2
exit 1
`)
	t.Setenv("ESHU_MCP_BIN", fakeBin)

	cmd := &cobra.Command{}
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	})
	if err == nil {
		t.Fatal("defaultRunLocalMCP() succeeded on pre-local-sqlite postgres startup error, want error")
	}
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) {
		t.Fatalf("error %T (%v) does not implement ExitCode()", err, err)
	}
	if coded.ExitCode() != 1 {
		t.Errorf("ExitCode() = %d, want 1", coded.ExitCode())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty stdout on error", out.String())
	}
	msg := err.Error()
	for _, want := range []string{fakeBin, "exit 1", "--local-sqlite --transport stdio", "ESHU_MCP_BIN"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error = %q, want substring %q", msg, want)
		}
	}
}
