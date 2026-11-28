// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

const (
	quietHostReproveTest = "TestSupplyChainImpactWinnersQuietAbsoluteReproveLive"
	quietHostSoakTest    = "TestSupplyChainImpactWinnersStagingAutovacuumSoakLive"
)

// runQuietHostHarnesses re-executes this test binary for the named harness
// tests and returns the verbose output plus whether the child exited zero.
// Every child gets empty database DSNs and the require switch, so a harness
// that gets past its opt-in can only fail at the load gate or the REQUIRE
// gate and can never open a database.
func runQuietHostHarnesses(t *testing.T, tests []string, env ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command(os.Args[0],
		"-test.run=^("+strings.Join(tests, "|")+")$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"ESHU_POSTGRES_TEST_DSN=",
		"ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN=",
		"ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1",
		quietHostHarnessEnv+"=",
		"ESHU_SOAK_VACUUM_OFF=",
	)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("start child test binary: %v", err)
	}
	return string(out), err == nil
}

func requireVerdictLine(t *testing.T, out, verdict, test string) {
	t.Helper()
	if !strings.Contains(out, "--- "+verdict+": "+test) {
		t.Errorf("want %q verdict line for %s, got output:\n%s", verdict, test, out)
	}
}

func rejectVerdictLine(t *testing.T, out, verdict, test string) {
	t.Helper()
	if strings.Contains(out, "--- "+verdict+": "+test) {
		t.Errorf("unexpected %q verdict line for %s, got output:\n%s", verdict, test, out)
	}
}

// TestQuietHostHarnessOptIn pins the #11738 contract: the quiet-host
// landing-gate harnesses run only on an explicit request, so a default
// package run cannot VOID on host load.
func TestQuietHostHarnessOptIn(t *testing.T) {
	both := []string{quietHostReproveTest, quietHostSoakTest}

	t.Run("default run skips both harnesses", func(t *testing.T) {
		out, ok := runQuietHostHarnesses(t, both)
		if !ok {
			t.Errorf("default run must exit zero, got failure:\n%s", out)
		}
		for _, name := range both {
			requireVerdictLine(t, out, "SKIP", name)
			rejectVerdictLine(t, out, "FAIL", name)
		}
	})

	t.Run("opt-in reaches the unchanged load gate", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("the load entry gate needs /proc/loadavg; other platforms skip inside it")
		}
		out, ok := runQuietHostHarnesses(t, both, quietHostHarnessEnv+"=1")
		if ok {
			t.Errorf("opted-in run with no database must not pass:\n%s", out)
		}
		for _, name := range both {
			requireVerdictLine(t, out, "FAIL", name)
			rejectVerdictLine(t, out, "SKIP", name)
		}
	})

	t.Run("RED mode without opt-in fails closed", func(t *testing.T) {
		out, ok := runQuietHostHarnesses(t, []string{quietHostSoakTest}, "ESHU_SOAK_VACUUM_OFF=1")
		if ok {
			t.Errorf("RED mode without the opt-in must not pass:\n%s", out)
		}
		requireVerdictLine(t, out, "FAIL", quietHostSoakTest)
		rejectVerdictLine(t, out, "SKIP", quietHostSoakTest)
		// The refusal must name both variables; a load-gate failure would not.
		for _, name := range []string{"ESHU_SOAK_VACUUM_OFF", quietHostHarnessEnv} {
			if !strings.Contains(out, name) {
				t.Errorf("refusal must name %s, got output:\n%s", name, out)
			}
		}
	})
}
