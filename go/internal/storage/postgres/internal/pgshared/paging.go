// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

// ListFactsByKindPageSize matches the root package's factBatchSize (500) so
// reducer handlers avoid thousands of tiny Postgres round trips while still
// bounding each hydration chunk or cursor page. The root package aliases its
// listFactsByKindPageSize constant to this value and a root test pins the
// two together, so the values cannot drift apart.
const ListFactsByKindPageSize = 500

// FactBatchSize is the number of rows per multi-row INSERT batch (500),
// matching ListFactsByKindPageSize.
const FactBatchSize = ListFactsByKindPageSize
