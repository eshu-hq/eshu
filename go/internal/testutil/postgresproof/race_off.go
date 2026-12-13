// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !race

package postgresproof

// raceDetectorEnabled reports a -race build; without -race, capped client
// receive buffers are logged rather than failing the dial.
const raceDetectorEnabled = false
