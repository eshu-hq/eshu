// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
)

// runWithUser runs the OCI runner with user and returns the value that reached
// --user and whether the container runtime was called at all.
func runWithUser(t *testing.T, user string) (got string, launched bool, err error) {
	t.Helper()
	runner := OCIRunner{Image: testDigest, User: user, Exec: func(_ context.Context, _ string, args []string, _ []byte, _, _ io.Writer) error {
		launched = true
		i := slices.Index(args, "--user")
		if i < 0 || i+1 >= len(args) {
			t.Fatalf("argv %q has no --user value", args)
		}
		got = args[i+1]
		return nil
	}}
	err = runner.Run(context.Background(), nil, io.Discard, io.Discard)
	return got, launched, err
}

// A plugin container must never start as root, and a name is refused because
// the plugin image's own /etc/passwd decides which uid the name maps to.
func TestOCIRunnerUserRefusesRootAndMalformedValues(t *testing.T) {
	t.Parallel()
	attacks := map[string]string{
		"root uid":              "0",
		"root uid padded":       "000",
		"root uid and gid":      "0:0",
		"root uid, other gid":   "0:1000",
		"root gid":              "1000:0",
		"root gid padded":       "1000:00",
		"root name":             "root",
		"root name and group":   "root:root",
		"root name upper":       "ROOT",
		"other name":            "nobody",
		"uid with group name":   "1000:wheel",
		"space":                 " ",
		"tab and newline":       "\t\n",
		"leading space":         " 1000",
		"trailing newline":      "1000\n",
		"inner space":           "1000 :1000",
		"flag long":             "--privileged",
		"flag short":            "-v",
		"negative uid":          "-1",
		"negative gid":          "1000:-1",
		"plus sign":             "+1000",
		"missing uid":           ":1000",
		"missing gid":           "1000:",
		"colon only":            ":",
		"three parts":           "1000:1000:1000",
		"hex":                   "0x3e8",
		"decimal point":         "1000.0",
		"underscore":            "1_000",
		"uid past int32":        "2147483648",
		"uid wraps to zero":     "4294967296",
		"gid wraps to zero":     "1000:4294967296",
		"uid past uint64":       "18446744073709551616",
		"non-ASCII digits":      "\u0661\u0660\u0660\u0660",
		"embedded second flag":  "1000 --privileged",
		"equals-separated flag": "1000=--privileged",
	}
	for name, user := range attacks {
		_, launched, err := runWithUser(t, user)
		if !errors.Is(err, ErrConfig) {
			t.Errorf("%s %q: err = %v, want ErrConfig", name, user, err)
		}
		if launched {
			t.Errorf("%s %q: the container runtime was called", name, user)
		}
	}
}

// An unset User selects the fixed non-root default. A bare uid is pinned to a
// gid of the same number, because a container runtime gives a uid that is
// absent from the image's /etc/passwd the root group.
func TestOCIRunnerUserAcceptsNonRootNumericValues(t *testing.T) {
	t.Parallel()
	safe := map[string]string{
		"":                      "65532:65532",
		"1":                     "1:1",
		"1000":                  "1000:1000",
		"1000:2000":             "1000:2000",
		"65532:65532":           "65532:65532",
		"01000:02000":           "1000:2000",
		"2147483647:2147483647": "2147483647:2147483647",
	}
	for user, want := range safe {
		got, launched, err := runWithUser(t, user)
		if err != nil || !launched {
			t.Errorf("%q: launched = %v, err = %v", user, launched, err)
			continue
		}
		if got != want {
			t.Errorf("%q: --user = %q, want %q", user, got, want)
		}
	}
}
