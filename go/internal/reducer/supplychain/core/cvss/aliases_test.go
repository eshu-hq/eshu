// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cvss

import (
	"testing"

	contractcvss "github.com/eshu-hq/eshu/go/internal/contract/model/supply/cvss"
)

// TestAliasesMirrorContract pins the alias package to the contract: every
// re-exported literal, sentinel, and function must resolve to the identical
// value, so a caller importing this path observes the canonical tables.
func TestAliasesMirrorContract(t *testing.T) {
	t.Parallel()

	if BucketCritical != "critical" {
		t.Fatalf("BucketCritical = %q, want %q", BucketCritical, "critical")
	}
	if contractcvss.BucketCritical != BucketCritical {
		t.Fatal("BucketCritical drifted from the contract literal")
	}
	if BucketNone != "none" {
		t.Fatalf("BucketNone = %q, want %q", BucketNone, "none")
	}
	if contractcvss.BucketNone != BucketNone {
		t.Fatal("BucketNone drifted from the contract literal")
	}
	if ScoreSourceDerivedFromVector != "derived_from_vector" {
		t.Fatalf("ScoreSourceDerivedFromVector = %q", ScoreSourceDerivedFromVector)
	}
	if contractcvss.ScoreSourceDerivedFromVector != ScoreSourceDerivedFromVector {
		t.Fatal("ScoreSourceDerivedFromVector drifted from the contract literal")
	}
	if ErrMalformedVector != contractcvss.ErrMalformedVector {
		t.Fatal("ErrMalformedVector identity drifted from the contract sentinel")
	}
	for _, vector := range []string{
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H",
		"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N",
	} {
		want, err := contractcvss.BaseScore(vector)
		if err != nil {
			t.Fatalf("contract BaseScore(%q) error: %v", vector, err)
		}
		got, err := BaseScore(vector)
		if err != nil {
			t.Fatalf("alias BaseScore(%q) error: %v", vector, err)
		}
		if got != want {
			t.Fatalf("alias BaseScore(%q) = %+v, want %+v", vector, got, want)
		}
	}
	if got, want := BucketSQL("fact.payload"), contractcvss.BucketSQL("fact.payload"); got != want {
		t.Fatal("alias BucketSQL drifted from the contract rendering")
	}
	if got, want := Bucket(9.5), contractcvss.Bucket(9.5); got != want || got != BucketCritical {
		t.Fatalf("alias Bucket(9.5) = %q, want %q", got, want)
	}
}
