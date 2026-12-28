// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPRStateQueueAndDriftErrorCases(t *testing.T) {
	t.Parallel()

	t.Run("empty_and_self_queued", func(t *testing.T) {
		t.Parallel()
		e := newGreenEnv(t)
		e.gh.queue.Entries = nil
		out, _, code := e.run()
		if code != 0 || !strings.Contains(out, "PASS merge-queue queue empty") {
			t.Fatalf("empty queue failed: code=%d\n%s", code, out)
		}

		e2 := newGreenEnv(t)
		e2.gh.queue.Entries = []QueueEntry{{Position: 1, HeadCommit: "x", PRNumber: testPR}}
		out2, _, code2 := e2.run()
		if code2 != 0 || !strings.Contains(out2, "PR #100 is already queued") || !strings.Contains(out2, "PASS merge-queue queue empty") {
			t.Fatalf("self-queued failed: code=%d\n%s", code2, out2)
		}
	})

	t.Run("in_group_variants", func(t *testing.T) {
		t.Parallel()
		e := newGreenEnv(t)
		e.queueSelf()
		var runs []CheckRun
		for i := 0; i < 124; i++ {
			runs = append(runs, CheckRun{Name: fmt.Sprintf("check-%d", i), Status: "completed", Conclusion: "success"})
		}
		runs = append(runs,
			CheckRun{Name: "go-core-complete", Status: "completed", Conclusion: "success"},
			CheckRun{Name: "go-race-complete", Status: "completed", Conclusion: "success"},
			CheckRun{Name: "docs", Status: "completed", Conclusion: "skipped"},
		)
		e.gh.checkRuns = runs
		out, _, code := e.run()
		if code != 0 || !strings.Contains(out, "PASS checks      IN-GROUP: complete; go-core-complete,go-race-complete=success; mergeStateStatus=UNKNOWN (PR is in a merge group)") || !strings.Contains(out, "rows=127 pending=0 fail=0 unknown=0") {
			t.Fatalf("in-group UNKNOWN failed: code=%d\n%s", code, out)
		}

		ePend := newGreenEnv(t)
		ePend.queueSelf()
		ePend.gh.checkRuns = append(ePend.gh.checkRuns, CheckRun{Name: "go-race", Status: "in_progress"})
		outP, _, codeP := ePend.run()
		if codeP != 0 || !strings.Contains(outP, "pending=1: go-race") || !strings.Contains(outP, "PASS checks      IN-GROUP: complete;") {
			t.Fatalf("in-group pending failed: code=%d\n%s", codeP, outP)
		}

		eFail := newGreenEnv(t)
		eFail.queueSelf()
		eFail.gh.checkRuns = append(eFail.gh.checkRuns, CheckRun{Name: "go-core", Status: "completed", Conclusion: "failure"})
		outF, _, codeF := eFail.run()
		assertSingleRed(t, outF, codeF, "checks")

		eClean := newGreenEnv(t)
		eClean.queueSelf()
		eClean.gh.pr.MergeStateStatus = "CLEAN"
		outC, _, codeC := eClean.run()
		if codeC != 0 || !strings.Contains(outC, "IN-GROUP: complete; go-core-complete,go-race-complete=success; mergeStateStatus=CLEAN") {
			t.Fatalf("in-group CLEAN failed: code=%d\n%s", codeC, outC)
		}

		for _, state := range []string{"BLOCKED", "DIRTY", "BEHIND"} {
			eState := newGreenEnv(t)
			eState.queueSelf()
			eState.gh.pr.MergeStateStatus = state
			outS, _, codeS := eState.run()
			assertSingleRed(t, outS, codeS, "checks")
			if !strings.Contains(outS, "IN-GROUP: mergeStateStatus="+state+"; ") {
				t.Fatalf("missing state %s:\n%s", state, outS)
			}
		}

		eUnk := newGreenEnv(t)
		eUnk.gh.pr.MergeStateStatus = "UNKNOWN"
		outU, _, codeU := eUnk.run()
		assertSingleRed(t, outU, codeU, "checks")
		if !strings.Contains(outU, "mergeStateStatus=UNKNOWN; ") {
			t.Fatalf("non-queued UNKNOWN:\n%s", outU)
		}
	})

	t.Run("pr_state_and_drift_and_truncation_reds", func(t *testing.T) {
		t.Parallel()
		eHead := newGreenEnv(t)
		out, _, code := eHead.runWithSHA(testTipOK)
		assertSingleRed(t, out, code, "pr-state")

		eDraft := newGreenEnv(t)
		eDraft.gh.pr.IsDraft = true
		out, _, code = eDraft.run()
		assertSingleRed(t, out, code, "pr-state")

		eMerged := newGreenEnv(t)
		eMerged.gh.pr.State = "MERGED"
		out, _, code = eMerged.run()
		assertSingleRed(t, out, code, "pr-state")

		for _, mode := range []string{"rev-list", "diff-main", "diff-head"} {
			eDrift := newGreenEnv(t)
			switch mode {
			case "rev-list":
				eDrift.git.revListErr = errors.New("boom")
			case "diff-main":
				eDrift.git.mainFilesErr = errors.New("boom")
			case "diff-head":
				eDrift.git.headFilesErr = errors.New("boom")
			}
			out, _, code = eDrift.run()
			assertSingleRed(t, out, code, "merge-main")
		}

		eQTrunc := newGreenEnv(t)
		eQTrunc.gh.queue.HasNextPage = true
		out, _, code = eQTrunc.run()
		assertSingleRed(t, out, code, "merge-queue")

		eTTrunc := newGreenEnv(t)
		eTTrunc.gh.threads.HasNextPage = true
		out, _, code = eTTrunc.run()
		assertSingleRed(t, out, code, "threads")

		eUnres := newGreenEnv(t)
		eUnres.gh.threads.Nodes = []bool{true, false}
		out, _, code = eUnres.run()
		assertSingleRed(t, out, code, "threads")
	})
}

func TestChecksArmCases(t *testing.T) {
	t.Parallel()

	t.Run("pending_non_required_checks_pass_with_note", func(t *testing.T) {
		t.Parallel()
		for _, st := range []string{"in_progress", "queued"} {
			e := newGreenEnv(t)
			e.gh.checkRuns = append(e.gh.checkRuns, CheckRun{Name: "go-race", Status: st})
			out, _, code := e.run()
			if code != 0 || !strings.Contains(out, "pending=1: go-race") {
				t.Fatalf("status=%s failed: code=%d\n%s", st, code, out)
			}
		}
	})

	t.Run("failing_cancelled_timed_out_action_required_zero_unclassified", func(t *testing.T) {
		t.Parallel()
		for _, c := range []string{"failure", "cancelled", "timed_out", "action_required"} {
			e := newGreenEnv(t)
			e.gh.checkRuns = append(e.gh.checkRuns, CheckRun{Name: "e2e", Status: "completed", Conclusion: c})
			out, _, code := e.run()
			assertSingleRed(t, out, code, "checks")
			if !strings.Contains(out, "fail=1: e2e; ") {
				t.Fatalf("conclusion=%s:\n%s", c, out)
			}
		}

		eZero := newGreenEnv(t)
		eZero.gh.checkRuns = nil
		out, _, code := eZero.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "no check rows reported for "+testHeadSHA) {
			t.Fatalf("zero checks:\n%s", out)
		}

		eStale := newGreenEnv(t)
		eStale.gh.checkRuns = append(eStale.gh.checkRuns, CheckRun{Name: "future-check", Status: "completed", Conclusion: "stale"})
		out, _, code = eStale.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "unclassified=1") {
			t.Fatalf("stale conclusion:\n%s", out)
		}
	})

	t.Run("required_absent_skipped_and_read_errors", func(t *testing.T) {
		t.Parallel()
		for _, ctx := range []string{"go-core-complete", "go-race-complete"} {
			e := newGreenEnv(t)
			var kept []CheckRun
			for _, r := range e.gh.checkRuns {
				if r.Name != ctx {
					kept = append(kept, r)
				}
			}
			e.gh.checkRuns = kept
			out, _, code := e.run()
			assertSingleRed(t, out, code, "checks")
			if !strings.Contains(out, ctx+"=absent; ") {
				t.Fatalf("absent %s:\n%s", ctx, out)
			}
		}

		eSkip := newGreenEnv(t)
		for i := range eSkip.gh.checkRuns {
			if eSkip.gh.checkRuns[i].Name == "go-race-complete" {
				eSkip.gh.checkRuns[i].Conclusion = "skipped"
			}
		}
		out, _, code := eSkip.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "go-race-complete=skipped; ") {
			t.Fatalf("skipped required:\n%s", out)
		}

		eReadErr := newGreenEnv(t)
		eReadErr.gh.checkRunsErr = &ghAPIError{exitCode: 1, firstErr: "simulated failure"}
		out, _, code = eReadErr.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "gh api check-runs read failed (exit 1)") {
			t.Fatalf("check-runs read error:\n%s", out)
		}

		eStatusErr := newGreenEnv(t)
		eStatusErr.gh.statusesErr = &ghAPIError{exitCode: 1, firstErr: "simulated status failure"}
		out, _, code = eStatusErr.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "gh api commit status read failed (exit 1)") {
			t.Fatalf("status read error:\n%s", out)
		}
	})

	t.Run("aggregate_and_dispositions_and_unstable_and_precedence", func(t *testing.T) {
		t.Parallel()
		ePend := newGreenEnv(t)
		ePend.gh.statuses[0].State = "pending"
		out, _, code := ePend.run()
		if code != 0 || !strings.Contains(out, "required-gates-complete=pending (not ruleset-required; does not block)") {
			t.Fatalf("rgc pending:\n%s", out)
		}

		eAbs := newGreenEnv(t)
		eAbs.gh.statuses = nil
		out, _, code = eAbs.run()
		if code != 0 || !strings.Contains(out, "required-gates-complete=absent (not ruleset-required; does not block)") {
			t.Fatalf("rgc absent:\n%s", out)
		}

		eRed := newGreenEnv(t)
		eRed.gh.statuses[0].State = "failure"
		out, _, code = eRed.run("--dispositioned", "required-gates-complete=#9094 aggregate not required")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "required-gates-complete=failure (latest-attempt red cannot be dispositioned)") ||
			!strings.Contains(out, "dispositioned: required-gates-complete=#9094 aggregate not required (ignored: latest-attempt red cannot be dispositioned)") {
			t.Fatalf("rgc red dispositioned:\n%s", out)
		}

		eOther := newGreenEnv(t)
		eOther.gh.checkRuns = append(eOther.gh.checkRuns, CheckRun{Name: "e2e", Status: "completed", Conclusion: "failure"})
		out, _, code = eOther.run("--dispositioned", "required-gates-complete=#9094")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "dispositioned: required-gates-complete=#9094 (unused: no superseded red attempt)") {
			t.Fatalf("unused disposition:\n%s", out)
		}

		eReqDisp := newGreenEnv(t)
		for i := range eReqDisp.gh.checkRuns {
			if eReqDisp.gh.checkRuns[i].Name == "go-core-complete" {
				eReqDisp.gh.checkRuns[i].Conclusion = "failure"
			}
		}
		out, _, code = eReqDisp.run("--dispositioned", "go-core-complete=#1")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "dispositioned: go-core-complete=#1 (ignored: ruleset-required)") {
			t.Fatalf("ruleset disposition:\n%s", out)
		}

		eSpaced := newGreenEnv(t)
		eSpaced.gh.checkRuns = append(eSpaced.gh.checkRuns, CheckRun{Name: "queue-selection / select", Status: "completed", Conclusion: "failure"})
		out, _, code = eSpaced.run("--dispositioned", "queue-selection / select=#9094 a=b")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "dispositioned: queue-selection / select=#9094 a=b (ignored: latest-attempt red cannot be dispositioned)") {
			t.Fatalf("spaced disposition:\n%s", out)
		}

		eExt := newGreenEnv(t)
		eExt.gh.pr.MergeStateStatus = "UNSTABLE"
		eExt.gh.statuses = append(eExt.gh.statuses, CommitStatus{Context: "external-status", State: "error"})
		out, _, code = eExt.run("--dispositioned", "external-status=#4242 external reporter down")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "external-status=error (commit status; latest-attempt red cannot be dispositioned)") {
			t.Fatalf("external status:\n%s", out)
		}

		ePrec := newGreenEnv(t)
		ePrec.gh.checkRuns = append(ePrec.gh.checkRuns, CheckRun{Name: "required-gates-complete", Status: "completed", Conclusion: "failure"})
		out, _, code = ePrec.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "required-gates-complete=failure (") {
			t.Fatalf("check run precedence:\n%s", out)
		}

		ePrecOK := newGreenEnv(t)
		ePrecOK.gh.checkRuns = append(ePrecOK.gh.checkRuns, CheckRun{Name: "required-gates-complete", Status: "completed", Conclusion: "success"})
		ePrecOK.gh.statuses = nil
		out, _, code = ePrecOK.run()
		if code != 0 {
			t.Fatalf("check run success without status should pass:\n%s", out)
		}

		eAdd := newGreenEnv(t)
		eAdd.contexts.ruleset = append(eAdd.contexts.ruleset, "go-extra-complete")
		eAdd.contexts.manifest = append(eAdd.contexts.manifest, "go-extra-complete")
		out, _, code = eAdd.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "go-extra-complete=absent; ") {
			t.Fatalf("ruleset add:\n%s", out)
		}

		eDrop := newGreenEnv(t)
		eDrop.contexts.ruleset = []string{"go-core-complete"}
		eDrop.contexts.manifest = []string{"go-core-complete", "required-gates-complete"}
		var kept []CheckRun
		for _, r := range eDrop.gh.checkRuns {
			if r.Name != "go-race-complete" {
				kept = append(kept, r)
			}
		}
		eDrop.gh.checkRuns = kept
		out, _, code = eDrop.run()
		if code != 0 || !strings.Contains(out, "complete; go-core-complete=success;") {
			t.Fatalf("ruleset drop:\n%s", out)
		}

		eUnr := newGreenEnv(t)
		eUnr.contexts.err = errors.New("boom")
		_, stderr, code := eUnr.run()
		if code != 2 || !strings.Contains(stderr, "cannot read the ruleset-required contexts") {
			t.Fatalf("unreadable contexts: code=%d stderr=%s", code, stderr)
		}

		eEmpty := newGreenEnv(t)
		eEmpty.contexts.ruleset = nil
		_, stderr, code = eEmpty.run()
		if code != 2 || !strings.Contains(stderr, "cannot read the ruleset-required contexts") {
			t.Fatalf("empty ruleset: code=%d stderr=%s", code, stderr)
		}
	})
}
