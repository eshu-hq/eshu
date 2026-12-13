// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build race

package postgresproof

// raceDetectorEnabled reports a -race build, where the latency proofs require
// the client receive buffer they asked for.
const raceDetectorEnabled = true
