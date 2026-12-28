// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"strings"
	"testing"
)

func TestSuiteAndSupersededAttemptCases(t *testing.T) {
	t.Parallel()

	t.Run("S1_to_S6_check_suites", func(t *testing.T) {
		t.Parallel()
		dropRow := func(runs []CheckRun, name string) []CheckRun {
			var out []CheckRun
			for _, r := range runs {
				if r.Name != name {
					out = append(out, r)
				}
			}
			return out
		}

		e1 := newGreenEnv(t)
		e1.gh.checkRuns = append(dropRow(e1.gh.checkRuns, "go-core-complete"),
			CheckRun{ID: i64(1), Name: "go-core-complete", Status: "completed", Conclusion: "failure", Suite: 10},
			CheckRun{ID: i64(2), Name: "go-core-complete", Status: "completed", Conclusion: "success", Suite: 20},
		)
		out, _, code := e1.run()
		if code != 0 || !strings.Contains(out, "go-core-complete: newest suite 20 wins; superseded suite(s): 10") || !strings.Contains(out, "multi-suite: go-core-complete (2 suites: 10, 20)") {
			t.Fatalf("S1:\n%s", out)
		}

		for _, st := range []string{"queued", "in_progress"} {
			e := newGreenEnv(t)
			e.gh.checkRuns = append(dropRow(e.gh.checkRuns, "go-race-complete"),
				CheckRun{ID: i64(1), Name: "go-race-complete", Status: st, Suite: 10},
				CheckRun{ID: i64(2), Name: "go-race-complete", Status: "completed", Conclusion: "success", Suite: 20},
			)
			out, _, code = e.run()
			if code != 0 || !strings.Contains(out, "rows=7 pending=0 fail=0 unknown=0") {
				t.Fatalf("S1b %s:\n%s", st, out)
			}
		}

		e2 := newGreenEnv(t)
		e2.gh.checkRuns = append(dropRow(e2.gh.checkRuns, "go-core-complete"),
			CheckRun{ID: i64(1), Name: "go-core-complete", Status: "completed", Conclusion: "success", Suite: 10},
			CheckRun{ID: i64(2), Name: "go-core-complete", Status: "completed", Conclusion: "failure", Suite: 20},
		)
		out, _, code = e2.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "go-core-complete=failure; ") {
			t.Fatalf("S2:\n%s", out)
		}

		e3 := newGreenEnv(t)
		e3.gh.checkRuns = append(e3.gh.checkRuns,
			CheckRun{ID: i64(3), Name: "lint-orphan", Status: "completed", Conclusion: "failure", Suite: 10},
			CheckRun{ID: i64(4), Name: "lint-orphan", Status: "completed", Conclusion: "success", Suite: 20},
		)
		out, _, code = e3.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "fail=1: lint-orphan -- older run on the same SHA still counted") || !strings.Contains(out, "multi-suite: lint-orphan (2 suites: 10, 20)") {
			t.Fatalf("S3:\n%s", out)
		}

		e4 := newGreenEnv(t)
		e4.gh.checkRuns = append(e4.gh.checkRuns, CheckRun{ID: i64(100), Name: "queue-selection / select", Status: "completed", Conclusion: "success", Suite: 1})
		for n := int64(2); n <= 14; n++ {
			e4.gh.checkRuns = append(e4.gh.checkRuns, CheckRun{ID: i64(100 + n), Name: "queue-selection / select", Status: "queued", Suite: n})
		}
		out, _, code = e4.run()
		if code != 0 || !strings.Contains(out, "rows=20 pending=13 ") || !strings.Contains(out, "pending=13: queue-selection / select -- older run") {
			t.Fatalf("S4:\n%s", out)
		}

		e6 := newGreenEnv(t)
		e6.gh.checkRuns = append(dropRow(e6.gh.checkRuns, "go-core-complete"),
			CheckRun{ID: i64(5), Name: "go-core-complete", Status: "completed", Conclusion: "failure", Suite: 0},
			CheckRun{ID: i64(6), Name: "go-core-complete", Status: "completed", Conclusion: "success", Suite: 20},
		)
		out, _, code = e6.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "go-core-complete=failure; ") || strings.Contains(out, "superseded suite") {
			t.Fatalf("S6:\n%s", out)
		}
	})

	t.Run("superseded_attempts_10148", func(t *testing.T) {
		t.Parallel()
		const gate = "call-reducer-contention-gate / reducer contention gate"
		seedAttempts := func(e *testCaseEnv, name, first, second string) {
			e.gh.checkRuns = append(e.gh.checkRuns, CheckRun{
				ID: i64(2002), Name: name, Status: "completed", Conclusion: second, Suite: 9,
			})
			e.gh.checkRunsAll = append(append([]CheckRun(nil), e.gh.checkRuns...), CheckRun{
				ID: i64(2001), Name: name, Status: "completed", Conclusion: first, CompletedAt: "2026-11-05T08:42:36Z", Suite: 9,
			})
			e.gh.checkRunsAllOK = true
		}

		eRed := newGreenEnv(t)
		seedAttempts(eRed, gate, "failure", "success")
		out, _, code := eRed.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "superseded-red=1: "+gate+" (check run 2001, failure, 2026-11-05T08:42:36Z)") ||
			!strings.Contains(out, "pass --dispositioned "+gate+"=<issue-or-reason> to accept") {
			t.Fatalf("superseded red:\n%s", out)
		}

		eDisp := newGreenEnv(t)
		seedAttempts(eDisp, gate, "failure", "success")
		out, _, code = eDisp.run("--dispositioned", gate+"=#10148 cap-sized red, rerun green")
		if code != 0 || !strings.Contains(out, "applied: 1 superseded red attempt(s)") {
			t.Fatalf("superseded red dispositioned:\n%s", out)
		}

		eWrong := newGreenEnv(t)
		seedAttempts(eWrong, gate, "failure", "success")
		out, _, code = eWrong.run("--dispositioned", "other gate=#1 unrelated")
		assertSingleRed(t, out, code, "checks")

		for _, first := range []string{"success", "cancelled"} {
			e := newGreenEnv(t)
			seedAttempts(e, gate, first, "success")
			out, _, code = e.run()
			if code != 0 {
				t.Fatalf("superseded %s should pass:\n%s", first, out)
			}
		}

		for _, first := range []string{"timed_out", "action_required"} {
			e := newGreenEnv(t)
			seedAttempts(e, gate, first, "success")
			out, _, code = e.run()
			assertSingleRed(t, out, code, "checks")
			if !strings.Contains(out, "(check run 2001, "+first+", ") {
				t.Fatalf("superseded %s:\n%s", first, out)
			}
		}

		eReq := newGreenEnv(t)
		seedAttempts(eReq, "go-core-complete", "failure", "success")
		out, _, code = eReq.run("--dispositioned", "go-core-complete=#10148 flaky")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "ruleset-required check cannot be dispositioned") || !strings.Contains(out, "(ignored: ruleset-required)") {
			t.Fatalf("ruleset superseded:\n%s", out)
		}

		eStillRed := newGreenEnv(t)
		seedAttempts(eStillRed, gate, "failure", "failure")
		out, _, code = eStillRed.run("--dispositioned", gate+"=#10148 still failing")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "(ignored: latest-attempt red cannot be dispositioned)") {
			t.Fatalf("still-red superseded:\n%s", out)
		}

		ePendingLatest := newGreenEnv(t)
		ePendingLatest.gh.checkRuns = append(ePendingLatest.gh.checkRuns, CheckRun{
			ID: i64(2002), Name: gate, Status: "in_progress", Suite: 9,
		})
		ePendingLatest.gh.checkRunsAll = append(append([]CheckRun(nil), ePendingLatest.gh.checkRuns...), CheckRun{
			ID: i64(2001), Name: gate, Status: "completed", Conclusion: "failure", CompletedAt: "2026-11-05T08:42:36Z", Suite: 9,
		})
		ePendingLatest.gh.checkRunsAllOK = true
		out, _, code = ePendingLatest.run("--dispositioned", gate+"=#10148 rerun still pending")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "latest attempt is not green and cannot be dispositioned") ||
			!strings.Contains(out, "(ignored: latest attempt is not green)") {
			t.Fatalf("pending-latest superseded:\n%s", out)
		}

		eRev := newGreenEnv(t)
		seedAttempts(eRev, "reviewd", "failure", "success")
		out, _, code = eRev.run("--dispositioned", "reviewd=#11381")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "(ignored: reviewd cannot be dispositioned)") {
			t.Fatalf("reviewd superseded:\n%s", out)
		}

		eUnst := newGreenEnv(t)
		seedAttempts(eUnst, gate, "failure", "success")
		eUnst.gh.pr.MergeStateStatus = "UNSTABLE"
		out, _, code = eUnst.run("--dispositioned", gate+"=#10148")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "mergeStateStatus=UNSTABLE; ") {
			t.Fatalf("UNSTABLE not excused:\n%s", out)
		}

		eAllErr := newGreenEnv(t)
		eAllErr.gh.checkAllErr = &ghAPIError{exitCode: 1, firstErr: "simulated filter=all failure"}
		out, _, code = eAllErr.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "gh api check-runs filter=all read failed (exit 1)") {
			t.Fatalf("filter=all error:\n%s", out)
		}
	})
}
