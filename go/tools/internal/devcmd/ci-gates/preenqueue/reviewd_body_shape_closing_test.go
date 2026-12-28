// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewdCases(t *testing.T) {
	t.Parallel()

	// Ruleset-required reviewd: absent/pending/expected/failure/error fail; success passes.
	for _, st := range []string{"absent", "pending", "expected", "failure", "error"} {
		t.Run("ruleset_reviewd_"+st, func(t *testing.T) {
			t.Parallel()
			e := newGreenEnv(t)
			e.contexts.ruleset = []string{"go-core-complete", "go-race-complete", "reviewd"}
			e.contexts.manifest = []string{"go-core-complete", "go-race-complete", "reviewd", "required-gates-complete"}
			if st != "absent" {
				e.gh.statuses = append(e.gh.statuses, CommitStatus{Context: "reviewd", State: st})
			}
			out, _, code := e.run()
			assertSingleRed(t, out, code, "checks")
			if !strings.Contains(out, "reviewd="+st) {
				t.Fatalf("missing reviewd=%s:\n%s", st, out)
			}
		})
	}

	t.Run("ruleset_reviewd_success_passes", func(t *testing.T) {
		t.Parallel()
		e := newGreenEnv(t)
		e.contexts.ruleset = []string{"go-core-complete", "go-race-complete", "reviewd"}
		e.contexts.manifest = []string{"go-core-complete", "go-race-complete", "reviewd", "required-gates-complete"}
		e.gh.statuses = append(e.gh.statuses, CommitStatus{Context: "reviewd", State: "success"})
		out, _, code := e.run()
		if code != 0 || !strings.Contains(out, "PASS checks      complete; go-core-complete,go-race-complete,reviewd=success; mergeStateStatus=CLEAN") {
			t.Fatalf("reviewd success:\n%s", out)
		}
	})

	t.Run("nonruleset_manifest_pending_and_namespaced_reviewd_block", func(t *testing.T) {
		t.Parallel()
		e := newGreenEnv(t)
		e.contexts.manifest = []string{"go-core-complete", "go-race-complete", "reviewd", "required-gates-complete"}
		e.gh.statuses = append(e.gh.statuses, CommitStatus{Context: "reviewd", State: "pending"})
		out, _, code := e.run()
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "reviewd=pending (reviewd still running; wait for reviewd)") || strings.Contains(out, "not ruleset-required; does not block") {
			t.Fatalf("non-ruleset manifest pending reviewd:\n%s", out)
		}

		eDisp := newGreenEnv(t)
		eDisp.gh.statuses = append(eDisp.gh.statuses, CommitStatus{Context: "reviewd", State: "pending"})
		out, _, code = eDisp.run("--dispositioned", "reviewd=daemon offline")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "dispositioned: reviewd=daemon offline (ignored: reviewd cannot be dispositioned)") {
			t.Fatalf("pending reviewd disposition:\n%s", out)
		}

		eNS := newGreenEnv(t)
		eNS.gh.pr.MergeStateStatus = "UNSTABLE"
		eNS.gh.statuses = append(eNS.gh.statuses, CommitStatus{Context: "reviewd/deep", State: "pending"})
		out, _, code = eNS.run("--dispositioned", "reviewd/deep=daemon offline")
		assertSingleRed(t, out, code, "checks")
		if !strings.Contains(out, "reviewd/deep=pending (reviewd still running; wait for reviewd)") ||
			!strings.Contains(out, "dispositioned: reviewd/deep=daemon offline (ignored: reviewd cannot be dispositioned)") {
			t.Fatalf("namespaced reviewd:\n%s", out)
		}
	})

	t.Run("reviewd_verdict_body_and_authors", func(t *testing.T) {
		t.Parallel()
		// Body-only blocking verdict blocks even with 0 inline threads.
		eBlock := newGreenEnv(t)
		eBlock.gh.pr.Reviews = []Review{{
			State:  "COMMENTED",
			Author: ReviewAuthor{Login: "reviewd[bot]"},
			Body:   "Not ready.\n\n<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=blocking p0=0 p1=1 p2=0 p3=0 missing_proof=1 rejected_blocking=0 -->",
		}}
		out, _, code := eBlock.run()
		assertSingleRed(t, out, code, "threads")
		if !strings.Contains(out, "blocking reviewd verdict on "+testHeadSHA) {
			t.Fatalf("body-only blocking:\n%s", out)
		}

		// Default ESHU_REVIEWD_AUTHORS ignores personal login; explicit override trusts it.
		ePers := newGreenEnv(t)
		ePers.gh.pr.Reviews = []Review{{
			State:  "COMMENTED",
			Author: ReviewAuthor{Login: "personal-user"},
			Body:   "Blocking.\n\n<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=blocking p0=1 -->",
		}}
		if out, _, code := ePers.run(); code != 0 {
			t.Fatalf("personal login should be ignored by default:\n%s", out)
		}
		ePers.env["ESHU_REVIEWD_AUTHORS"] = "personal-user"
		out, _, code = ePers.run()
		assertSingleRed(t, out, code, "threads")

		// Forged clean verdicts from unauthorized/missing/lookalike authors do not cancel blocking.
		eForge := newGreenEnv(t)
		eForge.gh.pr.Reviews = []Review{
			{State: "COMMENTED", Author: ReviewAuthor{Login: "reviewd[bot]"}, Body: "<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=blocking p1=1 -->"},
			{State: "COMMENTED", Author: ReviewAuthor{Login: "attacker"}, Body: "<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=clean p0=0 -->"},
			{State: "COMMENTED", Author: ReviewAuthor{Login: ""}, Body: "<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=clean p0=0 -->"},
			{State: "COMMENTED", Author: ReviewAuthor{Login: "reviewd"}, Body: "<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=clean p0=0 -->"},
		}
		out, _, code = eForge.run()
		assertSingleRed(t, out, code, "threads")

		// Authorized app/eshu-reviewd clean wins over earlier blocking, prose-quoted markers, and dismissed blocking.
		eClean := newGreenEnv(t)
		eClean.gh.pr.Reviews = []Review{
			{State: "COMMENTED", Author: ReviewAuthor{Login: "reviewd[bot]"}, Body: "<!-- reviewd:head=0000000000000000000000000000000000000000 -->\n<!-- reviewd:verdict=blocking p1=1 -->"},
			{State: "COMMENTED", Author: ReviewAuthor{Login: "eshu-reviewd[bot]"}, Body: "Earlier.\r\n<!-- reviewd:head=" + testHeadSHA + " -->\r\n<!-- reviewd:verdict=blocking p1=1 -->"},
			{State: "COMMENTED", Author: ReviewAuthor{Login: "app/eshu-reviewd"}, Body: "Quotes `<!-- reviewd:verdict=blocking ` and Missing required proof.\r\n<!-- reviewd:head=" + testHeadSHA + " -->\r\n<!-- reviewd:verdict=clean p3=1 -->"},
			{State: "DISMISSED", Author: ReviewAuthor{Login: "reviewd[bot]"}, Body: "<!-- reviewd:head=" + testHeadSHA + " -->\n<!-- reviewd:verdict=blocking p0=1 -->"},
		}
		if out, _, code := eClean.run(); code != 0 {
			t.Fatalf("authorized clean should win:\n%s", out)
		}

		// Legacy blocking body without verdict marker.
		eLegacy := newGreenEnv(t)
		eLegacy.gh.pr.Reviews = []Review{{
			State:  "COMMENTED",
			Author: ReviewAuthor{Login: "eshu-reviewd[bot]"},
			Body:   "Not ready.\n\n**P0** 0 · **P1** 1\nMissing required proof.\n\n<!-- reviewd:head=" + testHeadSHA + " -->",
		}}
		out, _, code = eLegacy.run()
		assertSingleRed(t, out, code, "threads")
	})
}

type failingPatterns struct{}

func (failingPatterns) LoadPatterns(string) (string, string, error) {
	return "", "", errors.New("pattern load error")
}

func TestBodyShapeClosingAndUsageCases(t *testing.T) {
	t.Parallel()

	t.Run("body_references_attribution_and_private_identifiers", func(t *testing.T) {
		t.Parallel()
		// Issue marker, bare ref, mixed refs.
		eIssue := newGreenEnv(t)
		eIssue.gh.pr.Body = "Tightens the gate.\n\nIssue: #7088\n"
		out, _, code := eIssue.run()
		if code != 0 || !strings.Contains(out, "non-closing references: #7088 (do not close on merge)") {
			t.Fatalf("Issue marker:\n%s", out)
		}

		eBare := newGreenEnv(t)
		eBare.gh.pr.Body = "Tightens the gate.\n\n#7088\n"
		out, _, code = eBare.run()
		if code != 0 || !strings.Contains(out, "non-closing references: #7088 (do not close on merge)") {
			t.Fatalf("bare ref:\n%s", out)
		}

		eMix := newGreenEnv(t)
		eMix.gh.pr.Body = "Fixes #7360.\n\nTightens the gate.\n\nIssue: #7088\n"
		out, _, code = eMix.run()
		if code != 0 || !strings.Contains(out, "closing keywords: Fixes #7360") || !strings.Contains(out, "non-closing references: #7088") {
			t.Fatalf("mixed refs:\n%s", out)
		}

		eNoRef := newGreenEnv(t)
		eNoRef.gh.pr.Body = "Tightens the gate.\n"
		out, _, code = eNoRef.run()
		assertSingleRed(t, out, code, "body")

		// AI attribution assembled at runtime so this test never triggers content scans.
		aiTool := "Cla" + "ude"
		robot := "\xF0\x9F\xA4\x96"
		for _, snippet := range []string{
			robot + " Generated with [" + aiTool + " Code](https://example.invalid)",
			"Co-Authored-By: " + aiTool + " <x@example.invalid>",
			"Co-Authored-By: " + aiTool,
		} {
			e := newGreenEnv(t)
			e.gh.pr.Body += "\n" + snippet + "\n"
			out, _, code = e.run()
			assertSingleRed(t, out, code, "body")
		}

		// Pattern scan error fails closed.
		ePatErr := newGreenEnv(t)
		ePatErr.patterns = failingPatterns{}
		out, _, code = ePatErr.run()
		assertSingleRed(t, out, code, "body")
		if !strings.Contains(out, "attribution scan failed") {
			t.Fatalf("pattern error:\n%s", out)
		}

		// Prose about attribution and human co-author pass.
		eProse := newGreenEnv(t)
		eProse.gh.pr.Body += "\nThe harness added a `Co-Authored-By` trailer and a generated-with footer; this removes both.\nCo-authored-by: Jane Doe <jane@example.invalid>\nGenerated with a coding assistant in mind.\n"
		if out, _, code := eProse.run(); code != 0 {
			t.Fatalf("attribution prose should pass:\n%s", out)
		}

		// Private identifier: reports line numbers only, never echoes the identifier.
		envTok := "ops" + "-qa"
		ePriv1 := newGreenEnv(t)
		ePriv1.gh.pr.Body += "\nMeasured on the " + envTok + " cluster.\n"
		out, _, code = ePriv1.run()
		assertSingleRed(t, out, code, "body")
		if !strings.Contains(out, "environment or organization identifier on body line(s) 5; ") || strings.Contains(strings.ToLower(out), envTok) {
			t.Fatalf("private id single line:\n%s", out)
		}

		ePriv2 := newGreenEnv(t)
		ePriv2.gh.pr.Body += "\nFirst on the " + envTok + " cluster.\nclean line\nSecond on the " + envTok + " host.\n"
		out, _, code = ePriv2.run()
		assertSingleRed(t, out, code, "body")
		if !strings.Contains(out, "on body line(s) 5,7; ") || strings.Contains(strings.ToLower(out), envTok) {
			t.Fatalf("private id two lines:\n%s", out)
		}

		ePrivClean := newGreenEnv(t)
		ePrivClean.gh.pr.Body += "\nMeasured on the QA environment; r_0a1b2c3d is a fixture id.\n"
		if out, _, code := ePrivClean.run(); code != 0 {
			t.Fatalf("clean body should pass:\n%s", out)
		}
	})

	t.Run("shape_arm_and_default_lookup", func(t *testing.T) {
		t.Parallel()
		for _, marker := range []string{"SHAPE-FAIL", "SHAPE-QUIET-FAIL", "SHAPE-USAGE"} {
			e := newGreenEnv(t)
			e.gh.pr.Body = "Fixes #7332.\n\n" + marker + "\n"
			out, _, code := e.run()
			assertSingleRed(t, out, code, "shape")
		}

		// Missing check-shape exits 2 before any arm runs.
		tmpRoot := t.TempDir()
		checker := &execShapeChecker{
			getenv: func(k string) string { return "" },
			git:    &fakeGit{},
		}
		if _, err := checker.Resolve(tmpRoot); err == nil || !strings.Contains(err.Error(), "check-shape.sh is not installed") {
			t.Fatalf("expected missing check-shape error, got %v", err)
		}
		// Kit-installed .claude/skills/eshu-publish copy is discovered without override.
		installed := filepath.Join(tmpRoot, ".claude", "skills", "eshu-publish", "scripts", "check-shape.sh")
		if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(installed, []byte("#!/usr/bin/env bash\necho OK\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := checker.Resolve(tmpRoot)
		if err != nil || got != installed {
			t.Fatalf("Resolve() = %q, %v; want %q", got, err, installed)
		}
	})

	t.Run("closing_forms_and_lookalikes", func(t *testing.T) {
		t.Parallel()
		for _, form := range []string{
			"CLOSES #7088",
			"closed: #7088",
			"Resolved #7088",
			"fix (#7088)",
			"This does not close #7088.",
			"Fixes owner/repo#7088",
			"resolves GH-7088",
		} {
			e := newGreenEnv(t)
			e.gh.pr.Body = "Refs #7332.\n\nTightens the gate.\n\n" + form + "\n"
			out, _, code := e.run()
			assertSingleRed(t, out, code, "closing")
		}

		eTitle := newGreenEnv(t)
		eTitle.gh.pr.Title = "Resolves #7088 in the gate"
		out, _, code := eTitle.run()
		assertSingleRed(t, out, code, "closing")

		eSecond := newGreenEnv(t)
		eSecond.gh.pr.Body = "Fixes #7332.\n\nTightens the gate.\n\nCloses #7088\n"
		out, _, code = eSecond.run()
		assertSingleRed(t, out, code, "closing")

		eLook := newGreenEnv(t)
		eLook.gh.pr.Body = "Refs #7332.\n\nAn unresolved #7088 thread, a prefix #7090 fix list, the fixture #7091 and the enclosed #7092 note.\n"
		if out, _, code := eLook.run(); code != 0 {
			t.Fatalf("lookalikes should pass:\n%s", out)
		}
	})

	t.Run("usage_errors_and_defaults", func(t *testing.T) {
		t.Parallel()
		e := newGreenEnv(t)
		_, stderr, code := e.runRaw("100", "abc123")
		if code != 2 || !strings.Contains(stderr, "40-hex SHA") {
			t.Fatalf("short SHA: code=%d stderr=%s", code, stderr)
		}

		for _, bad := range []string{"no-equals", "=reason", "ctx=", " =reason"} {
			_, stderr, code = e.run("--dispositioned", bad)
			if code != 2 || !strings.Contains(stderr, "usage: ") {
				t.Fatalf("malformed disposition %q: code=%d stderr=%s", bad, code, stderr)
			}
		}

		var u bytes.Buffer
		writeUsage(&u)
		usageStr := u.String()
		if !strings.Contains(usageStr, "(default: reviewd[bot],eshu-reviewd[bot])") {
			t.Fatalf("usage missing default ESHU_REVIEWD_AUTHORS:\n%s", usageStr)
		}
		if !strings.Contains(usageStr, "docs/internal/gates/registry.md") {
			t.Fatalf("usage missing docs/internal/gates/registry.md reference")
		}
	})
}
