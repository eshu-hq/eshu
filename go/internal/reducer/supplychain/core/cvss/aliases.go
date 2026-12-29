// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cvss

import contractcvss "github.com/eshu-hq/eshu/go/internal/contract/model/supply/cvss"

// Severity buckets, from most to least severe, mirroring the contract.
const (
	BucketCritical = contractcvss.BucketCritical
	BucketHigh     = contractcvss.BucketHigh
	BucketMedium   = contractcvss.BucketMedium
	BucketLow      = contractcvss.BucketLow
	BucketNone     = contractcvss.BucketNone
)

// Score sources recorded on a finding, mirroring the contract.
const (
	ScoreSourceReported          = contractcvss.ScoreSourceReported
	ScoreSourceDerivedFromVector = contractcvss.ScoreSourceDerivedFromVector
)

// Severity is one source's derived severity, mirroring the contract.
type Severity = contractcvss.Severity

// Result is a CVSS base score computed from a vector string, mirroring the contract.
type Result = contractcvss.Result

var (
	// ErrMalformedVector mirrors the contract sentinel.
	ErrMalformedVector = contractcvss.ErrMalformedVector
	// ErrUnsupportedVersion mirrors the contract sentinel.
	ErrUnsupportedVersion = contractcvss.ErrUnsupportedVersion
)

// Bucket returns the severity bucket of a CVSS score, mirroring the contract.
var Bucket = contractcvss.Bucket

// LabelBucket returns the severity bucket of a source label, mirroring the contract.
var LabelBucket = contractcvss.LabelBucket

// DeriveSeverity combines a score, a vector, and a label, mirroring the contract.
var DeriveSeverity = contractcvss.DeriveSeverity

// BaseScore computes the CVSS base score of a vector, mirroring the contract.
var BaseScore = contractcvss.BaseScore

// BucketSQL renders the SQL CASE severity-bucket expression, mirroring the contract.
var BucketSQL = contractcvss.BucketSQL
