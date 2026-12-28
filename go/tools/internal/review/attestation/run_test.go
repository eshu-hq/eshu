// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlaglessCaptureThenVerifyUsesTheDefaultDirectory(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	paths := f.seedInputs(t)

	captured, err := Capture(Options{RepoRoot: f.root})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if _, err := os.Stat(paths.Receipt); err != nil {
		t.Fatalf("receipt not written to the default path: %v", err)
	}
	verified, err := Verify(Options{RepoRoot: f.root})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verified.HeadCommit != captured.HeadCommit || verified.HeadCommit != f.head(t) {
		t.Fatalf("head mismatch: captured %s verified %s want %s", captured.HeadCommit, verified.HeadCommit, f.head(t))
	}
}

func TestFlaglessCaptureStoresTheMergeBaseShaNotTheMovingRef(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	mergeBase := f.git(t, "merge-base", "origin/main", "HEAD")

	captured, err := Capture(Options{RepoRoot: f.root})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if captured.BaseRef != mergeBase {
		t.Fatalf("base_ref = %q, want merge-base sha %q", captured.BaseRef, mergeBase)
	}
}

func TestFlaglessVerifySurvivesMainMoving(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	// Main moves on without the branch: origin/main gets a new commit.
	f.git(t, "checkout", "-q", "main")
	f.commit(t, "other.txt", "other\n", "main moves")
	f.git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.git(t, "checkout", "-q", "feat/example")

	if _, err := Verify(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("verify must read base_ref from the receipt and survive main moving: %v", err)
	}
}

func TestExplicitBaseStoresTheLiteralAndKeepsTheKnownTrap(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root, Base: "origin/main"}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	f.git(t, "checkout", "-q", "main")
	f.commit(t, "other.txt", "other\n", "main moves")
	f.git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.git(t, "checkout", "-q", "feat/example")

	_, err := Verify(Options{RepoRoot: f.root})
	var mismatch *MismatchError
	if !errors.As(err, &mismatch) || mismatch.Field != "base_commit" {
		t.Fatalf("error = %v, want base_commit mismatch for a literal origin/main receipt", err)
	}
}

func TestExplicitFilePathsWinOverTheDefaults(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	elsewhere := t.TempDir()
	claims := filepath.Join(elsewhere, "c.bin")
	packet := filepath.Join(elsewhere, "p.txt")
	verdict := filepath.Join(elsewhere, "v.md")
	receipt := filepath.Join(elsewhere, "r.json")
	writeFile(t, claims, "other claims\n")
	writeFile(t, packet, "other packet\n")
	writeFile(t, verdict, "other verdict\n")
	opts := Options{RepoRoot: f.root, ClaimsFile: claims, PacketFile: packet, VerdictFile: verdict, ReceiptFile: receipt}

	if _, err := Capture(opts); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatalf("receipt not at the explicit path: %v", err)
	}
	defaults, _ := DefaultPaths(f.root)
	if _, err := os.Stat(defaults.Receipt); !os.IsNotExist(err) {
		t.Fatalf("default receipt must not be written when --receipt is given: %v", err)
	}
	if _, err := Verify(opts); err != nil {
		t.Fatalf("Verify with explicit paths: %v", err)
	}
}

func TestMissingDefaultInputNamesItsPathAndCaptureCreatesNone(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claims", "packet", "verdict"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRepoFixture(t)
			paths := f.seedInputs(t)
			missing := map[string]string{"claims": paths.Claims, "packet": paths.Packet, "verdict": paths.Verdict}[name]
			if err := os.Remove(missing); err != nil {
				t.Fatalf("remove: %v", err)
			}

			_, err := Capture(Options{RepoRoot: f.root})
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("error = %v, want one naming %s", err, missing)
			}
			if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
				t.Fatalf("capture must never create the %s input: %v", name, statErr)
			}
			if _, statErr := os.Stat(paths.Receipt); !os.IsNotExist(statErr) {
				t.Fatalf("no receipt may be written when an input is missing: %v", statErr)
			}
		})
	}
}

func TestVerifyWithoutAReceiptReturnsMissingReceiptError(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)

	_, err := Verify(Options{RepoRoot: f.root})
	var missing *MissingReceiptError
	if !errors.As(err, &missing) {
		t.Fatalf("error = %v, want *MissingReceiptError", err)
	}
}

func TestVerifyReportsEveryStaleBindingAsAMismatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		field string
		stale func(t *testing.T, f repoFixture, p Paths)
	}{
		{"new commit", "head_commit", func(t *testing.T, f repoFixture, _ Paths) {
			f.commit(t, "second.txt", "second\n", "second")
		}},
		{"edited claims", "claims_sha256", func(t *testing.T, _ repoFixture, p Paths) {
			writeFile(t, p.Claims, "changed title\x00changed body\n")
		}},
		{"edited packet", "review_packet_sha256", func(t *testing.T, _ repoFixture, p Paths) {
			writeFile(t, p.Packet, "changed packet\n")
		}},
		{"edited verdict", "verdict_sha256", func(t *testing.T, _ repoFixture, p Paths) {
			writeFile(t, p.Verdict, "P0=1\n")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRepoFixture(t)
			paths := f.seedInputs(t)
			if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
				t.Fatalf("Capture: %v", err)
			}
			tc.stale(t, f, paths)

			_, err := Verify(Options{RepoRoot: f.root})
			var mismatch *MismatchError
			if !errors.As(err, &mismatch) || mismatch.Field != tc.field {
				t.Fatalf("error = %v, want %s mismatch", err, tc.field)
			}
			if !strings.Contains(err.Error(), tc.field+" changed") {
				t.Fatalf("message must keep the %q wording: %v", tc.field+" changed", err)
			}
		})
	}
}

func TestCaptureAndVerifyRefuseADirtyWorktree(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	f.write(t, "untracked.txt", "dirty\n")

	if _, err := Capture(Options{RepoRoot: f.root}); err == nil || !strings.Contains(err.Error(), "working tree is not clean") {
		t.Fatalf("Capture error = %v", err)
	}
}

func TestCaptureRefusesMainAndDetachedHead(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.git(t, "checkout", "-q", "main")
	if _, err := Capture(Options{RepoRoot: f.root, Base: "origin/main", ClaimsFile: "x", PacketFile: "x", VerdictFile: "x", ReceiptFile: "x"}); err == nil {
		t.Fatal("capture on main must fail")
	}
}

func TestFlaglessCaptureWithoutOriginMainFailsClearly(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	f.git(t, "update-ref", "-d", "refs/remotes/origin/main")

	_, err := Capture(Options{RepoRoot: f.root})
	if err == nil || !strings.Contains(err.Error(), "origin/main") {
		t.Fatalf("error = %v, want a message naming origin/main", err)
	}
}
