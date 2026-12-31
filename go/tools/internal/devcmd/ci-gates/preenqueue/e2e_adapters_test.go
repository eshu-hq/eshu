// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func TestRunMissingToolPreflightExit2(t *testing.T) {
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	t.Run("missing_GH_exits_2", func(t *testing.T) {
		missingGH := filepath.Join(t.TempDir(), "no-such-gh")
		t.Setenv("GH", missingGH)
		t.Setenv("GIT", "git")

		var stdout, stderr bytes.Buffer
		err := Run([]string{"100", sha}, &stdout, &stderr)
		if got := ExitCode(err); got != 2 {
			t.Fatalf("ExitCode=%d, want 2 (err=%v, stderr=%q)", got, err, stderr.String())
		}
		if !IsPrinted(err) {
			t.Fatalf("expected Printed=true")
		}
		want := fmt.Sprintf("pre-enqueue-check: %s is required", missingGH)
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr=%q, want substring %q", stderr.String(), want)
		}
	})

	t.Run("missing_GIT_exits_2", func(t *testing.T) {
		tmp := t.TempDir()
		fakeGH := filepath.Join(tmp, "fake-gh")
		writeExecutable(t, fakeGH, "#!/usr/bin/env bash\nexit 0\n")
		missingGIT := filepath.Join(tmp, "no-such-git")

		t.Setenv("GH", fakeGH)
		t.Setenv("GIT", missingGIT)

		var stdout, stderr bytes.Buffer
		err := Run([]string{"100", sha}, &stdout, &stderr)
		if got := ExitCode(err); got != 2 {
			t.Fatalf("ExitCode=%d, want 2 (err=%v, stderr=%q)", got, err, stderr.String())
		}
		if !IsPrinted(err) {
			t.Fatalf("expected Printed=true")
		}
		want := fmt.Sprintf("pre-enqueue-check: %s is required", missingGIT)
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr=%q, want substring %q", stderr.String(), want)
		}
	})
}

func setupE2ERepoClone(t *testing.T) (clone, headSHA, tipSHA string) {
	t.Helper()
	work := t.TempDir()
	seed := filepath.Join(work, "seed")
	runRealGit(t, "", "init", "-q", "-b", "main", seed)

	// Install minimal pattern scripts matching the repo's scripts/lib layout.
	libDir := filepath.Join(seed, "scripts", "lib", "common")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "ai-attribution-pattern.sh"),
		[]byte("AI_ATTRIBUTION_PATTERN='Co-Authored-By:.*(Claude|OpenAI)'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "private-identifier-pattern.sh"),
		[]byte("PRIVATE_IDENTIFIER_PATTERN='ACME-SECRET-CORP'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRealGit(t, seed, "add", "-A")
	runRealGit(t, seed, "commit", "-qm", "base")

	runRealGit(t, seed, "checkout", "-q", "-B", "feature", "main")
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("head\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRealGit(t, seed, "commit", "-qam", "feature change")
	headSHA = runRealGit(t, seed, "rev-parse", "HEAD")

	runRealGit(t, seed, "checkout", "-q", "-B", "q-tip", "main")
	if err := os.WriteFile(filepath.Join(seed, "b.txt"), []byte("tip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRealGit(t, seed, "add", "b.txt")
	runRealGit(t, seed, "commit", "-qm", "queue tip")
	tipSHA = runRealGit(t, seed, "rev-parse", "HEAD")
	runRealGit(t, seed, "checkout", "-q", "main")

	bare := filepath.Join(work, "origin.git")
	runRealGit(t, "", "clone", "-q", "--bare", seed, bare)
	runRealGit(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")

	clone = filepath.Join(work, "clone")
	runRealGit(t, "", "clone", "-q", "--single-branch", "--branch", "main", bare, clone)
	return clone, headSHA, tipSHA
}

func TestRunEndToEndWithRepoRootAndFakeAdapters(t *testing.T) {
	clone, headSHA, tipSHA := setupE2ERepoClone(t)
	toolsDir := t.TempDir()
	otherCwd := t.TempDir()

	// Decoy repo to populate ambient GIT_DIR and prove --repo-root strips it.
	decoy := filepath.Join(t.TempDir(), "decoy")
	runRealGit(t, "", "init", "-q", "-b", "main", decoy)

	fakeCIGates := filepath.Join(toolsDir, "fake-ci-gates")
	writeExecutable(t, fakeCIGates, `#!/usr/bin/env bash
set -euo pipefail
for arg in "$@"; do
  if [[ "$arg" == "--ruleset-only" ]]; then
    printf '%s\n' "go-core-complete" "go-race-complete" "reviewd"
    exit 0
  fi
done
printf '%s\n' "go-core-complete" "go-race-complete" "reviewd" "optional-manifest-check"
`)

	fakeShape := filepath.Join(toolsDir, "check-shape.sh")
	writeExecutable(t, fakeShape, `#!/usr/bin/env bash
set -euo pipefail
if [[ "${FAKE_SHAPE_FAIL:-0}" == "1" ]]; then
  echo "FAIL missing required heading"
  exit 1
fi
echo "PASS body shape ok"
`)

	fakeGH := filepath.Join(toolsDir, "fake-gh")
	writeExecutable(t, fakeGH, fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
mode="${FAKE_GH_MODE:-green}"
if [[ "$1" == "repo" && "$2" == "view" ]]; then
  if [[ -n "${GIT_DIR:-}" ]]; then
    echo "GIT_DIR leaked into gh repo view" >&2
    exit 1
  fi
  if [[ "$(pwd -P)" != "$(cd %q && pwd -P)" ]]; then
    echo "gh repo view ran in $(pwd -P), want %s" >&2
    exit 1
  fi
  echo '{"nameWithOwner":"eshu-hq/eshu"}'
  exit 0
fi
if [[ "$1" == "pr" && "$2" == "view" ]]; then
  pr="$3"
  if [[ "$mode" == "null-json" ]]; then
    echo "null"
    exit 0
  fi
  if [[ "$pr" == "202" ]]; then
    echo '{"files":[{"path":"b.txt"}]}'
    exit 0
  fi
  cat <<'JSON'
{"state":"OPEN","isDraft":false,"headRefOid":%q,"mergeStateStatus":"CLEAN","title":"Tighten pre-enqueue adapter checks","body":"Fixes #7332.\n\nEnd-to-end adapter verification.\n","files":[{"path":"a.txt"}],"reviews":[{"state":"APPROVED","author":{"login":"reviewd[bot]"},"body":"<!-- reviewd:verdict head=%s status=clean -->"}]}
JSON
  exit 0
fi
if [[ "$1" == "api" && "$2" == "graphql" ]]; then
  args="$*"
  if [[ "$args" == *"mergeQueue"* ]]; then
    cat <<'JSON'
{"data":{"repository":{"mergeQueue":{"entries":{"pageInfo":{"hasNextPage":false},"nodes":[{"position":1,"headCommit":{"oid":%q},"pullRequest":{"number":202}}]}}}}}
JSON
    exit 0
  fi
  if [[ "$args" == *"reviewThreads"* ]]; then
    echo '{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":1,"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":true}]}}}}}'
    exit 0
  fi
fi
if [[ "$1" == "api" ]]; then
  endpoint="${*: -1}"
  if [[ "$mode" == "null-json" ]]; then
    echo "null"
    exit 0
  fi
  if [[ "$endpoint" == *"check-runs"*"filter=all"* ]]; then
    # Multi-page JSON objects with a superseded red attempt on unit-lint.
    printf '{"check_runs":[{"id":1,"name":"go-core-complete","status":"completed","conclusion":"success","completed_at":"2026-12-26T00:01:00Z","check_suite":{"id":10}},{"id":2,"name":"unit-lint","status":"completed","conclusion":"failure","completed_at":"2026-12-26T00:00:30Z","check_suite":{"id":10}}]}\n{"check_runs":[{"id":3,"name":"unit-lint","status":"completed","conclusion":"success","completed_at":"2026-12-26T00:02:00Z","check_suite":{"id":10}},{"id":4,"name":"go-race-complete","status":"completed","conclusion":"success","completed_at":"2026-12-26T00:02:10Z","check_suite":{"id":11}}]}\n'
    exit 0
  fi
  if [[ "$endpoint" == *"check-runs"* ]]; then
    # Multi-page latest check-runs response.
    printf '{"check_runs":[{"id":1,"name":"go-core-complete","status":"completed","conclusion":"success","check_suite":{"id":10}},{"id":3,"name":"unit-lint","status":"completed","conclusion":"success","check_suite":{"id":10}}]}\n{"check_runs":[{"id":4,"name":"go-race-complete","status":"completed","conclusion":"success","check_suite":{"id":11}}]}\n'
    exit 0
  fi
  if [[ "$endpoint" == *"/status?"* ]]; then
    echo '{"state":"success","statuses":[{"context":"reviewd","state":"success"}]}'
    exit 0
  fi
fi
echo "unexpected fake-gh args: $*" >&2
exit 1
`, clone, clone, headSHA, headSHA, tipSHA))

	t.Run("green_from_unrelated_cwd_with_repo_root_and_stripped_GIT_DIR", func(t *testing.T) {
		t.Chdir(otherCwd)
		t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
		t.Setenv("GIT_WORK_TREE", decoy)
		t.Setenv("GH", fakeGH)
		t.Setenv("GIT", "git")
		t.Setenv("PRE_ENQUEUE_REPO", "")
		t.Setenv("PRE_ENQUEUE_REMOTE", "origin")
		t.Setenv("PRE_ENQUEUE_CI_GATES", fakeCIGates)
		t.Setenv("PRE_ENQUEUE_CHECK_SHAPE", fakeShape)
		t.Setenv("FAKE_GH_MODE", "green")
		t.Setenv("FAKE_SHAPE_FAIL", "0")

		var stdout, stderr bytes.Buffer
		err := Run([]string{"--repo-root", clone, "--dispositioned", "unit-lint=#9999", "100", headSHA}, &stdout, &stderr)
		out := stdout.String()
		if got := ExitCode(err); got != 0 {
			t.Fatalf("ExitCode=%d, want 0 (err=%v)\nstdout:\n%s\nstderr:\n%s", got, err, out, stderr.String())
		}
		if countPrefixLines(out, "PASS ") != 8 || countPrefixLines(out, "FAIL ") != 0 {
			t.Fatalf("expected 8 PASS and 0 FAIL:\n%s", out)
		}
		for _, want := range []string{
			"PASS pr-state",
			"PASS merge-main",
			fmt.Sprintf("clean against queue tip %s (#202)", tipSHA),
			"dispositioned: unit-lint=#9999 (applied: 1 superseded red attempt(s))",
			"PASS checks",
			"PASS threads",
			"PASS body",
			"PASS shape",
			"PASS closing",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in output:\n%s", want, out)
			}
		}
	})

	t.Run("shape_script_failure_fails_shape_arm", func(t *testing.T) {
		t.Chdir(otherCwd)
		t.Setenv("GH", fakeGH)
		t.Setenv("GIT", "git")
		t.Setenv("PRE_ENQUEUE_REPO", "")
		t.Setenv("PRE_ENQUEUE_CI_GATES", fakeCIGates)
		t.Setenv("PRE_ENQUEUE_CHECK_SHAPE", fakeShape)
		t.Setenv("FAKE_GH_MODE", "green")
		t.Setenv("FAKE_SHAPE_FAIL", "1")

		var stdout, stderr bytes.Buffer
		err := Run([]string{"--repo-root", clone, "--dispositioned", "unit-lint=#9999", "100", headSHA}, &stdout, &stderr)
		assertSingleRed(t, stdout.String(), ExitCode(err), "shape")
	})

	t.Run("null_json_from_gh_fails_closed", func(t *testing.T) {
		t.Chdir(otherCwd)
		t.Setenv("GH", fakeGH)
		t.Setenv("GIT", "git")
		t.Setenv("PRE_ENQUEUE_REPO", "")
		t.Setenv("PRE_ENQUEUE_CI_GATES", fakeCIGates)
		t.Setenv("PRE_ENQUEUE_CHECK_SHAPE", fakeShape)
		t.Setenv("FAKE_GH_MODE", "null-json")
		t.Setenv("FAKE_SHAPE_FAIL", "0")

		var stdout, stderr bytes.Buffer
		err := Run([]string{"--repo-root", clone, "100", headSHA}, &stdout, &stderr)
		out := stdout.String()
		if got := ExitCode(err); got != 1 {
			t.Fatalf("ExitCode=%d, want 1\nstdout:\n%s\nstderr:\n%s", got, out, stderr.String())
		}
		for _, want := range []string{
			"FAIL pr-state    gh pr view 100 returned no PR JSON",
			"gh api check-runs returned unparseable rows",
			"gh api commit status returned unparseable JSON",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in:\n%s", want, out)
			}
		}
	})
}

func TestParsePaginatedCheckRunsValidation(t *testing.T) {
	t.Parallel()

	badPayloads := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "  \n\t "},
		{"null", "null"},
		{"array", "[]"},
		{"string", `"oops"`},
		{"number", "42"},
		{"missing_check_runs", `{}`},
		{"null_check_runs", `{"check_runs":null}`},
		{"null_element", `{"check_runs":[null]}`},
		{"primitive_element", `{"check_runs":[123]}`},
		{"second_page_null", `{"check_runs":[{"name":"ok","status":"completed","conclusion":"success"}]}` + "\nnull\n"},
		{"truncated_json", `{"check_runs":[{"name":"ok"`},
	}
	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := parsePaginatedCheckRuns([]byte(tc.raw)); err == nil {
				t.Fatalf("parsePaginatedCheckRuns(%q) succeeded, want error", tc.raw)
			}
		})
	}

	t.Run("valid_empty_array", func(t *testing.T) {
		t.Parallel()
		runs, err := parsePaginatedCheckRuns([]byte(`{"total_count":0,"check_runs":[]}`))
		if err != nil || len(runs) != 0 {
			t.Fatalf("got runs=%v err=%v, want empty nil err", runs, err)
		}
	})

	t.Run("valid_multi_page", func(t *testing.T) {
		t.Parallel()
		raw := `{"check_runs":[{"id":1,"name":"a","status":"completed","conclusion":"success","check_suite":{"id":7}}]}` +
			"\n" + `{"check_runs":[{"id":2,"name":"b","status":"in_progress"}]}`
		runs, err := parsePaginatedCheckRuns([]byte(raw))
		if err != nil || len(runs) != 2 || runs[0].Suite != 7 || runs[1].Suite != 0 {
			t.Fatalf("unexpected runs=%+v err=%v", runs, err)
		}
	})
}

func TestGHAdapterRejectsNullMalformedAndAPIErrors(t *testing.T) {
	// Write fakeGH and every wrapper script before calling t.Parallel() so no
	// executable is open for writing while sibling subtests or other parallel
	// tests (e.g. git execs) fork/exec, preventing Linux ETXTBSY flakes.
	dir := t.TempDir()
	fakeGH := filepath.Join(dir, "gh-payload")
	writeExecutable(t, fakeGH, `#!/usr/bin/env bash
if [[ "${TEST_RC:-0}" != "0" ]]; then
  echo "HTTP 502 Bad Gateway: upstream timeout" >&2
  exit "${TEST_RC}"
fi
printf '%s' "${TEST_PAYLOAD}"
`)

	nextID := 0
	newPayloadClient := func(payload string, rc int) *execGHClient {
		nextID++
		script := filepath.Join(dir, fmt.Sprintf("gh-wrap-%d", nextID))
		writeExecutable(t, script, fmt.Sprintf("#!/usr/bin/env bash\nexport TEST_PAYLOAD=%q\nexport TEST_RC=%d\nexec %q \"$@\"\n", payload, rc, fakeGH))
		return &execGHClient{bin: script}
	}

	badPayloads := []string{"null", "[]", `"str"`, "123", "", "{bad"}
	badClients := make([]*execGHClient, len(badPayloads))
	for i, bad := range badPayloads {
		badClients[i] = newPayloadClient(bad, 0)
	}
	badStatusPayloads := []string{`{"statuses":null}`, `{"statuses":[null]}`, `{"statuses":[42]}`}
	badStatusClients := make([]*execGHClient, len(badStatusPayloads))
	for i, payload := range badStatusPayloads {
		badStatusClients[i] = newPayloadClient(payload, 0)
	}
	emptyStatusClient := newPayloadClient(`{}`, 0)
	nullMQClient := newPayloadClient(`{"data":{"repository":{"mergeQueue":{"entries":{"pageInfo":{"hasNextPage":false},"nodes":[null]}}}}}`, 0)
	nullRTClient := newPayloadClient(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":1,"pageInfo":{"hasNextPage":false},"nodes":[null]}}}}}`, 0)
	apiErrClient := newPayloadClient("", 22)

	missingBin := filepath.Join(dir, "no-such-gh")
	nonExecBin := filepath.Join(dir, "non-exec-gh")
	if err := os.WriteFile(nonExecBin, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o600); err != nil {
		t.Fatalf("write non-executable %s: %v", nonExecBin, err)
	}

	t.Parallel()

	for i, bad := range badPayloads {
		c := badClients[i]
		t.Run("non_object_"+bad, func(t *testing.T) {
			t.Parallel()
			if _, err := c.RepoSlug(); err == nil {
				t.Errorf("RepoSlug(%q) succeeded, want error", bad)
			}
			if _, err := c.ViewPR("o/r", 1); err == nil {
				t.Errorf("ViewPR(%q) succeeded, want error", bad)
			}
			if _, err := c.ViewPRFiles("o/r", 1); err == nil {
				t.Errorf("ViewPRFiles(%q) succeeded, want error", bad)
			}
			if _, err := c.MergeQueue("o", "r"); err == nil {
				t.Errorf("MergeQueue(%q) succeeded, want error", bad)
			}
			if _, err := c.CheckRuns("o/r", "abc", false); err == nil {
				t.Errorf("CheckRuns(%q) succeeded, want error", bad)
			}
			if _, err := c.CommitStatuses("o/r", "abc"); err == nil {
				t.Errorf("CommitStatuses(%q) succeeded, want error", bad)
			}
			if _, err := c.ReviewThreads("o", "r", 1); err == nil {
				t.Errorf("ReviewThreads(%q) succeeded, want error", bad)
			}
		})
	}

	t.Run("commit_statuses_null_field_and_null_element", func(t *testing.T) {
		t.Parallel()
		for i, payload := range badStatusPayloads {
			if _, err := badStatusClients[i].CommitStatuses("o/r", "abc"); err == nil {
				t.Errorf("CommitStatuses(%s) succeeded, want error", payload)
			}
		}
		if st, err := emptyStatusClient.CommitStatuses("o/r", "abc"); err != nil || len(st) != 0 {
			t.Errorf("CommitStatuses({}) = %v, %v; want empty nil err", st, err)
		}
	})

	t.Run("graphql_null_nodes_rejected", func(t *testing.T) {
		t.Parallel()
		if _, err := nullMQClient.MergeQueue("o", "r"); err == nil {
			t.Errorf("MergeQueue with null node succeeded, want error")
		}
		if _, err := nullRTClient.ReviewThreads("o", "r", 1); err == nil {
			t.Errorf("ReviewThreads with null node succeeded, want error")
		}
	})

	t.Run("api_exit_error_carries_code_and_first_line", func(t *testing.T) {
		t.Parallel()
		_, err := apiErrClient.CheckRuns("o/r", "abc", false)
		var apiErr *ghAPIError
		if !errors.As(err, &apiErr) || apiErr.exitCode != 22 || !strings.Contains(apiErr.firstErr, "HTTP 502") {
			t.Fatalf("CheckRuns API error = %v, want ghAPIError(22, HTTP 502)", err)
		}
		_, err2 := apiErrClient.CommitStatuses("o/r", "abc")
		if !errors.As(err2, &apiErr) || apiErr.exitCode != 22 {
			t.Fatalf("CommitStatuses API error = %v, want ghAPIError(22)", err2)
		}
	})

	t.Run("exec_start_error_preserved_in_ghAPIError", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			bin     string
			wantErr error
		}{
			{name: "missing_binary", bin: missingBin, wantErr: os.ErrNotExist},
			{name: "non_executable_binary", bin: nonExecBin, wantErr: os.ErrPermission},
		}
		for _, tc := range cases {
			c := &execGHClient{bin: tc.bin}
			for _, call := range []struct {
				op  string
				run func() error
			}{
				{op: "CheckRuns", run: func() error { _, err := c.CheckRuns("o/r", "abc", false); return err }},
				{op: "CommitStatuses", run: func() error { _, err := c.CommitStatuses("o/r", "abc"); return err }},
			} {
				err := call.run()
				var apiErr *ghAPIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("%s/%s: err = %v, want *ghAPIError", tc.name, call.op, err)
				}
				if apiErr.exitCode != 1 || strings.TrimSpace(apiErr.firstErr) == "" {
					t.Fatalf("%s/%s: got %q (exitCode=%d, firstErr=%q), want non-empty exec error",
						tc.name, call.op, apiErr.Error(), apiErr.exitCode, apiErr.firstErr)
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("%s/%s: errors.Is(%v, %v) = false", tc.name, call.op, err, tc.wantErr)
				}
			}
		}
	})
}
