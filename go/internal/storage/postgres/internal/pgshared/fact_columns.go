// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

// ColumnsPerFactRow is the number of columns in the fact_records INSERT:
// the 17 content columns plus domain_family (#11944) appended last. The
// conflict clause deliberately leaves domain_family out of DO UPDATE SET
// (it is a pure function of fact_kind), so a cross-family kind change on
// an existing row fails closed on the 506 CHECK instead of moving leaves.
const ColumnsPerFactRow = 18
