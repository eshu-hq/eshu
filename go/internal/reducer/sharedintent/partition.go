// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"

// PartitionHashForKey returns the stable uint64 hash prefix used to assign a
// shared projection key to worker partitions.
var PartitionHashForKey = contractintent.PartitionHashForKey

// PartitionForKey returns the stable partition id for one shared projection
// key. Uses SHA256 and takes the first 8 bytes as big-endian uint64 mod
// partitionCount.
var PartitionForKey = contractintent.PartitionForKey

// RowsForPartition returns intent rows whose partition key belongs to one
// worker partition.
var RowsForPartition = contractintent.RowsForPartition
