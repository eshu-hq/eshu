// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fanout reopens cross-scope supply-chain impact holders after a
// committing pass changes CVE findings, advisory groups, SBOM product criteria,
// vulnerability suppressions, or git manifest dependencies.
//
// FanoutRunner bounds holder reads with adaptive hot-key splitting, narrows
// in-flight claims to passes running before load end, prefilters already-queued
// holders whose pending stamp covers the change, caps per-claim reopens with
// durable continuation lists, and clears replay flags under a lease-and-stamp
// fence when a stamped one-hop pass proves disjoint from the flagged CVEs.
package fanout
